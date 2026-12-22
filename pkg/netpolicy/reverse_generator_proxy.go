package netpolicy

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// ReverseGeneratorProxyEnv selects whether a reverse-connected generator dials
// its controller through HTTP_PROXY / HTTPS_PROXY / NO_PROXY. It is read by the
// generator process.
const ReverseGeneratorProxyEnv = "APEXLOAD_REVERSE_GENERATOR_PROXY"

const (
	ReverseGeneratorProxyOff = "off"
	// ReverseGeneratorProxyFromEnv is the default: these generators often run
	// outside the cluster, where the environment proxy may be the only route to
	// the controller, and they used it before the setting existed.
	ReverseGeneratorProxyFromEnv = "env"
)

// ReverseGeneratorProxyMode returns the normalized mode. The error does not
// echo the configured value.
func ReverseGeneratorProxyMode() (string, error) {
	switch raw := strings.ToLower(strings.TrimSpace(os.Getenv(ReverseGeneratorProxyEnv))); raw {
	case "", ReverseGeneratorProxyFromEnv:
		return ReverseGeneratorProxyFromEnv, nil
	case ReverseGeneratorProxyOff:
		return ReverseGeneratorProxyOff, nil
	default:
		return "", fmt.Errorf("invalid %s value: must be %q or %q", ReverseGeneratorProxyEnv, ReverseGeneratorProxyOff, ReverseGeneratorProxyFromEnv)
	}
}

// ReverseGeneratorProxyFunc returns the proxy selector for mode, or nil for no
// proxy. It must stay ProxyFromEnvironment, not EnvironmentProxy: the connector
// always used the net/http selector, and the two read the upper-case and
// lower-case variables in opposite orders.
func ReverseGeneratorProxyFunc(mode string) func(*http.Request) (*url.URL, error) {
	if mode == ReverseGeneratorProxyOff {
		return nil
	}
	return ProxyFromEnvironment
}
