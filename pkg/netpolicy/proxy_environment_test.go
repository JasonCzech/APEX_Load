package netpolicy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/netpolicy/netpolicytest"
)

// Every value contains "s3cr" or "2024" only inside its password.
func TestEnvironmentProxyNeverShowsCredentialsOrDisagreesWithRequests(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		display     string
		direct      bool
		wantErr     bool
		problem     string
	}{
		{"plain", "http://user:s3cr3t@proxy.corp:3128", "http://proxy.corp:3128", false, false, ""},
		{"host and port", "proxy.corp:3128", "http://proxy.corp:3128", false, false, ""},
		{"password with @", "http://user:s3cr@t@proxy.corp:3128", "http://proxy.corp:3128", false, false, ""},
		{"password with colon", "http://user:s3cr:t@proxy.corp:3128", "http://proxy.corp:3128", false, false, ""},
		{"password with %40", "http://user:s3cr%40t@proxy.corp:3128", "http://proxy.corp:3128", false, false, ""},
		{"password with # after digits", "http://svc:2024#x@proxy.corp:3128", "invalid", false, true, "percent-encode"},
		{"password with / after digits", "svc:2024/ab@proxy.corp:3128", "invalid", false, true, "percent-encode"},
		{"password with ? after digits", "http://svc:2024?ab@proxy.corp:3128", "invalid", false, true, "percent-encode"},
		{"password with /", "http://user:s3cr/t@proxy.corp:3128", "invalid", false, true, "percent-encode"},
		{"password with space", "http://user:s3cr t@proxy.corp:3128", "invalid", false, true, "percent-encode"},
		{"not a URL", "s3cr words", "invalid", false, true, "cannot be parsed"},
		{"bad port", "http://proxy.corp:bad", "invalid", false, true, "cannot be parsed"},
		{"bad port, other scheme", "ftp://proxy.corp:bad", "invalid", false, true, "cannot be parsed"},
		{"one slash missing", "http:/proxy.corp:3128", "invalid", false, true, "cannot be parsed"},
		{"empty port", "http://proxy.corp:", "http://proxy.corp:", false, false, ""},
		{"no host", "http://:3128", "http://:3128", false, false, ""},
		{"port only", ":3128", "http://:3128", false, false, ""},
		{"port only with credentials", "http://user:s3cr3t@:3128", "http://:3128", false, false, ""},
		{"empty port and path", "http://proxy.corp://", "http://proxy.corp:", false, false, ""},
		{"trailing newline", "http://proxy.corp:3128\n", "invalid", true, false, "connect directly; it has surrounding whitespace"},
		{"leading space", " http://proxy.corp:3128", "invalid", true, false, "connect directly; it has surrounding whitespace"},
		{"tab", "http://proxy.corp:3128\t", "invalid", true, false, "connect directly; it has surrounding whitespace"},
		{"trailing space", "http://proxy.corp:3128 ", "invalid", false, true, "surrounding whitespace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			netpolicytest.SetProxyEnv(t, tc.value)
			for _, scheme := range []string{"http", "https"} {
				state := DescribeEnvironmentProxy(scheme)
				if state.Display != tc.display || state.Direct != tc.direct || (state.Problem == "") != (tc.problem == "") || !strings.Contains(state.Problem, tc.problem) {
					t.Fatalf("%s: %+v", scheme, state)
				}
				proxyURL, err := EnvironmentProxy()(&url.URL{Scheme: scheme, Host: "target.example"})
				if (err != nil) != tc.wantErr || (err == nil && proxyURL == nil) != tc.direct {
					t.Fatalf("%s: a request uses proxy=%v err=%v, but the report says %+v", scheme, proxyURL != nil, err, state)
				}
				text := state.Display + state.Problem
				if err != nil {
					text += err.Error()
				}
				if strings.Contains(text, "s3cr") || strings.Contains(text, "2024") || strings.Contains(text, "svc") {
					t.Fatalf("credentials shown: %q", text)
				}
			}
		})
	}
}

func TestDescribeEnvironmentProxyPrecedenceAndBypass(t *testing.T) {
	t.Run("precedence", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("environment names are case-insensitive")
		}
		netpolicytest.SetProxyEnv(t, "http://upper.corp:3128")
		t.Setenv("https_proxy", "http://lower.corp:3128")
		if got := DescribeEnvironmentProxy("https"); got.Setting != "https_proxy" || got.Display != "http://lower.corp:3128" || got.Direct {
			t.Fatalf("https = %+v, want the lower-case variable", got)
		}
		if got := DescribeEnvironmentProxy("http"); got.Setting != "HTTP_PROXY" || got.Display != "http://upper.corp:3128" {
			t.Fatalf("http = %+v", got)
		}
		if got := DescribeProxyFromEnvironment("https"); got.Setting != "HTTPS_PROXY" || got.Display != "http://upper.corp:3128" {
			t.Fatalf("https = %+v, want the upper-case variable", got)
		}
		t.Setenv("HTTPS_PROXY", "")
		if got := DescribeProxyFromEnvironment("https"); got.Setting != "https_proxy" || got.Display != "http://lower.corp:3128" {
			t.Fatalf("https = %+v, want the only variable that is set", got)
		}
	})
	t.Run("bypass", func(t *testing.T) {
		netpolicytest.SetProxyEnv(t, "http://upper.corp:3128")
		t.Setenv("NO_PROXY", "*")
		if got := DescribeEnvironmentProxy("http"); !got.Direct || got.Problem != "" {
			t.Fatalf("NO_PROXY=*: %+v, want direct", got)
		}
	})
}

func TestProxyErrorsNameTheirCause(t *testing.T) {
	target := &url.URL{Scheme: "http", Host: "target.example"}
	for value, want := range map[string]error{
		"http://user:s3cr3t@proxy.corp:3128": errProxyCGI, // with REQUEST_METHOD
		"http://user:s3cr/t@proxy.corp:3128": errProxyAtSign,
		"s3cr words":                         errProxyNoHost,
	} {
		netpolicytest.SetProxyEnv(t, value)
		if want == errProxyCGI {
			t.Setenv("REQUEST_METHOD", "GET")
		}
		if _, err := EnvironmentProxy()(target); !errors.Is(err, want) {
			t.Errorf("%q: err = %v, want %v", value, err, want)
		}
		if got := DescribeEnvironmentProxy("http"); !strings.Contains(got.Problem, want.Error()) || strings.Contains(got.Problem, "s3cr") {
			t.Errorf("%q: %+v", value, got)
		}
	}
	for _, err := range []error{errProxyCGI, errProxyNoHost} {
		if strings.Contains(err.Error(), "percent-encode") {
			t.Errorf("wrong advice: %v", err)
		}
	}
}

// Every client that used net/http's selector before must still select what it
// does, whichever case of the variables is set. The selector caches the
// environment, so each case runs in its own process.
func TestProxyFromEnvironmentClientsSelectLikeNetHTTP(t *testing.T) {
	const caseEnv = "APEXLOAD_PROXY_SELECTOR_TEST_SUBPROC"
	if os.Getenv(caseEnv) != "" {
		UseCheckedDefaultTransportProxy()
		selectors := map[string]func(*http.Request) (*url.URL, error){
			"default transport":       http.DefaultTransport.(*http.Transport).Proxy,
			"default transport clone": http.DefaultTransport.(*http.Transport).Clone().Proxy,
			"reverse generator":       ReverseGeneratorProxyFunc(ReverseGeneratorProxyFromEnv),
		}
		wantErr := os.Getenv(caseEnv)
		for _, target := range []string{"http://target.example/", "https://target.example/", "https://upper-bypass.example/", "https://lower-bypass.example/"} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			want, _ := http.ProxyFromEnvironment(req)
			for name, selector := range selectors {
				got, err := selector(req)
				if wantErr != "ok" {
					if err == nil || err.Error() != wantErr {
						t.Errorf("%s %s: err = %v, want %q", name, target, err, wantErr)
					}
				} else if err != nil || (got == nil) != (want == nil) || got != nil && got.String() != want.String() {
					t.Errorf("%s %s: proxy = %v err = %v, net/http selects %v", name, target, got, err, want)
				}
			}
		}
		if wantErr != "ok" {
			_, err := http.Get("http://target.example/")
			if err == nil || !strings.Contains(err.Error(), wantErr) || strings.Contains(err.Error(), "2024") {
				t.Errorf("http.Get: %v", err)
			}
		}
		return
	}
	for name, tc := range map[string]struct {
		want string
		env  []string
	}{
		"different cases": {"ok", []string{
			"HTTP_PROXY=http://upper.corp:1", "http_proxy=http://lower.corp:1", "HTTPS_PROXY=http://upper.corp:2", "https_proxy=http://lower.corp:2",
			"NO_PROXY=upper-bypass.example", "no_proxy=lower-bypass.example",
		}},
		"lower case only": {"ok", []string{"http_proxy=http://lower.corp:1", "https_proxy=http://lower.corp:2", "no_proxy=lower-bypass.example"}},
		"no host":         {"ok", []string{"HTTP_PROXY=:3128", "HTTPS_PROXY=http://:3128"}},
		"unusable":        {errProxyAtSign.Error(), []string{"HTTP_PROXY=http://svc:2024#x@proxy.corp:3128", "HTTPS_PROXY=http://svc:2024#x@proxy.corp:3128"}},
	} {
		t.Run(name, func(t *testing.T) {
			netpolicytest.SetProxyEnv(t, "")
			cmd := exec.Command(os.Args[0], "-test.run=^TestProxyFromEnvironmentClientsSelectLikeNetHTTP$")
			cmd.Env = append(append(os.Environ(), caseEnv+"="+tc.want), tc.env...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		})
	}
}

// http.ProxyFromEnvironment caches the environment, so the shared check is what
// can be tested in process.
func TestCheckedProxyReplacesUnsafeURL(t *testing.T) {
	unsafe, err := url.Parse("http://svc:2024#x@proxy.corp:3128")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := checkedProxy(unsafe, nil); got != nil || err == nil || strings.Contains(err.Error(), "2024") {
		t.Fatalf("proxy=%v err=%v", got, err)
	}
	if got, err := checkedProxy(nil, &url.Error{Op: "parse", URL: "http://user:s3cr3t@proxy", Err: http.ErrNotSupported}); got != nil || err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("proxy=%v err=%v", got, err)
	}
	if got := ProxyDisplayURL(nil); got != ProxyDisplayInvalid {
		t.Fatalf("nil proxy = %q", got)
	}
}

func TestWrappedTransportRefusesUnsafeProxyURL(t *testing.T) {
	netpolicytest.SetProxyEnv(t, "http://svc:2024#x@proxy.corp:3128")
	t.Setenv(IntegrationProxyEnv, "env")
	_, err := WrapIntegrationTransport(&http.Transport{}, IntegrationProxyPolicy{}).RoundTrip(httptest.NewRequest(http.MethodGet, "http://target.example/", nil))
	if err == nil || strings.Contains(err.Error(), "2024") || strings.Contains(err.Error(), "svc") {
		t.Fatalf("err = %v", err)
	}
}
