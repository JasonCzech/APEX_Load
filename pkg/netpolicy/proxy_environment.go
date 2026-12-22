package netpolicy

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"unicode"

	"golang.org/x/net/http/httpproxy"
)

// ProxyDisplayInvalid stands in for a proxy URL that is unusable. No part of the
// raw value is shown, because it may hold a password.
const ProxyDisplayInvalid = "invalid"

// Fixed texts: a proxy URL can hold a password, so no error quotes it.
var (
	errProxyAtSign = errors.New(`the proxy URL has an "@" outside its user name and password: percent-encode special characters in them`)
	errProxyNoHost = errors.New("the proxy URL cannot be parsed or has no host and port")
	errProxyCGI    = errors.New("REQUEST_METHOD is set, so Go treats this process as a CGI program and refuses HTTP_PROXY: unset REQUEST_METHOD")
)

// CheckProxyURL refuses a parsed proxy URL that cannot name the proxy the
// operator meant. In http://svc:2024#x@proxy:3128 the unescaped "#" ends the
// authority, so Go would connect to host "svc", port 2024, and errors would quote
// the password. Every other URL that net/http can connect to is accepted, such as
// http://:3128, which is port 3128 on this machine.
func CheckProxyURL(proxyURL *url.URL) error {
	if proxyURL == nil {
		return errProxyNoHost
	}
	for _, part := range []string{proxyURL.Path, proxyURL.RawPath, proxyURL.RawQuery, proxyURL.Fragment, proxyURL.Opaque} {
		if strings.Contains(part, "@") {
			return errProxyAtSign
		}
	}
	if proxyURL.Host == "" {
		return errProxyNoHost
	}
	// Go retries a value it cannot parse with "http://" in front, which turns
	// "http://proxy:bad" into host "http:" and path "//proxy:bad", and
	// "http:/proxy:3128" into host "http:" and path "/proxy:3128".
	switch strings.ToLower(proxyURL.Host) {
	case "http:", "https:", "socks5:", "socks5h:":
		return errProxyNoHost
	}
	// The same for any other scheme. "http://proxy://", with nothing after the
	// slashes, is an empty port that net/http accepts.
	if strings.HasSuffix(proxyURL.Host, ":") && strings.HasPrefix(proxyURL.Path, "//") && proxyURL.Path != "//" {
		return errProxyNoHost
	}
	return nil
}

// ProxyDisplayURL returns the scheme, host and port of a proxy URL, never its
// userinfo, path or query. It returns ProxyDisplayInvalid when CheckProxyURL
// refuses the URL. Every log line and response that shows a proxy uses it.
func ProxyDisplayURL(proxyURL *url.URL) string {
	if CheckProxyURL(proxyURL) != nil {
		return ProxyDisplayInvalid
	}
	return (&url.URL{Scheme: proxyURL.Scheme, Host: proxyURL.Host}).String()
}

// EnvironmentProxy snapshots HTTP_PROXY / HTTPS_PROXY / NO_PROXY and returns the
// proxy selector. Its errors never quote the environment. It reads the lower-case
// names first, unlike ProxyFromEnvironment, so the two are not interchangeable.
func EnvironmentProxy() func(*url.URL) (*url.URL, error) {
	return checkedProxyFunc(httpproxy.FromEnvironment())
}

func checkedProxyFunc(config *httpproxy.Config) func(*url.URL) (*url.URL, error) {
	proxyForURL := config.ProxyFunc()
	return func(target *url.URL) (*url.URL, error) {
		return checkedProxy(proxyForURL(target))
	}
}

func checkedProxy(proxyURL *url.URL, err error) (*url.URL, error) {
	if err != nil {
		return nil, fixedProxyError(err)
	}
	if proxyURL == nil {
		return nil, nil
	}
	if err := CheckProxyURL(proxyURL); err != nil {
		return nil, err
	}
	return proxyURL, nil
}

// fixedProxyError maps a selector's error to one of the fixed texts above.
func fixedProxyError(err error) error {
	switch {
	case errors.Is(err, errProxyAtSign), errors.Is(err, errProxyCGI):
		return err
	case strings.HasPrefix(err.Error(), "refusing to use HTTP_PROXY"):
		return errProxyCGI
	default:
		return errProxyNoHost
	}
}

// ProxyFromEnvironment is http.ProxyFromEnvironment with the checks and errors of
// EnvironmentProxy. Like the original, it reads the upper-case names first and
// reads the environment once per process.
func ProxyFromEnvironment(req *http.Request) (*url.URL, error) {
	return checkedProxy(http.ProxyFromEnvironment(req))
}

// UseCheckedDefaultTransportProxy gives http.DefaultTransport, and every later
// clone of it, the checks of ProxyFromEnvironment. Call it once at startup.
func UseCheckedDefaultTransportProxy() {
	if transport, ok := http.DefaultTransport.(*http.Transport); ok {
		transport.Proxy = ProxyFromEnvironment
	}
}

// EnvironmentProxyState is what Go does with the proxy variable of one scheme.
type EnvironmentProxyState struct {
	// Setting is the variable Go reads, in the case it was found in.
	Setting string
	// Display is empty when no proxy is set, ProxyDisplayInvalid when it is
	// unusable, and otherwise the proxy without credentials.
	Display string
	// ProxyScheme is the lower-case scheme of a usable proxy.
	ProxyScheme string
	// Problem says why the value is unusable. It never quotes the value.
	Problem string
	// Direct is true when no request of this scheme uses a proxy.
	Direct bool
}

// DescribeEnvironmentProxy reports the proxy that EnvironmentProxy selects for
// "http" or "https" targets. It asks that selector, so it cannot disagree with it.
func DescribeEnvironmentProxy(scheme string) EnvironmentProxyState {
	return describeProxy(scheme, httpproxy.FromEnvironment(), strings.ToLower)
}

// DescribeProxyFromEnvironment is DescribeEnvironmentProxy for the clients that
// use ProxyFromEnvironment, which reads the upper-case names first.
func DescribeProxyFromEnvironment(scheme string) EnvironmentProxyState {
	upperFirst := func(name string) string {
		if value := os.Getenv(name); value != "" {
			return value
		}
		return os.Getenv(strings.ToLower(name))
	}
	return describeProxy(scheme, &httpproxy.Config{
		HTTPProxy:  upperFirst("HTTP_PROXY"),
		HTTPSProxy: upperFirst("HTTPS_PROXY"),
		NoProxy:    upperFirst("NO_PROXY"),
		CGI:        os.Getenv("REQUEST_METHOD") != "",
	}, strings.ToUpper)
}

// describeProxy describes config. preferredCase gives the variable name that
// config was read from first.
func describeProxy(scheme string, config *httpproxy.Config, preferredCase func(string) string) EnvironmentProxyState {
	name, raw := "HTTP_PROXY", config.HTTPProxy
	if scheme == "https" {
		name, raw = "HTTPS_PROXY", config.HTTPSProxy
	}
	state := EnvironmentProxyState{Setting: name}
	if raw == "" {
		state.Direct = true
		return state
	}
	if runtime.GOOS == "windows" {
		// Names are case-insensitive there, so both cases are one variable.
	} else if os.Getenv(preferredCase(name)) != "" {
		state.Setting = preferredCase(name)
	} else if os.Getenv(name) == "" {
		state.Setting = strings.ToLower(name)
	}
	sample := &url.URL{Scheme: scheme, Host: "proxy-check.invalid"}
	withNoProxy := checkedProxyFunc(config)
	unconditional := *config
	unconditional.NoProxy = ""
	proxyURL, err := checkedProxyFunc(&unconditional)(sample)

	hint := ""
	if raw != strings.TrimSpace(raw) || strings.ContainsFunc(raw, unicode.IsControl) {
		hint = "; it has surrounding whitespace or a control character, such as a trailing newline"
	}
	switch {
	case errors.Is(err, errProxyCGI):
		state.Display = ProxyDisplayInvalid
		state.Problem = state.Setting + " is not used, so requests that need it fail: " + err.Error()
	case err != nil:
		state.Display = ProxyDisplayInvalid
		state.Problem = state.Setting + " is not a valid proxy URL, so requests that need it fail: " + err.Error() + hint
	case proxyURL == nil:
		state.Display, state.Direct = ProxyDisplayInvalid, true
		state.Problem = state.Setting + " is not a valid proxy URL, so Go ignores it and requests connect directly" + hint
	default:
		state.Display = ProxyDisplayURL(proxyURL)
		state.ProxyScheme = strings.ToLower(proxyURL.Scheme)
		selected, selectErr := withNoProxy(sample)
		state.Direct = selectErr == nil && selected == nil // NO_PROXY=*
	}
	return state
}
