package deviceprovider

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// Device cloud providers. Both are written from the providers' public
// documentation (docs/guides/DEVICE_PROVIDER_CAPABILITIES.md) and tested
// only against fake servers: no session has been opened on either cloud.
const (
	// BrowserStack is BrowserStack App Automate.
	BrowserStack = "browserstack"
	// Kobiton is the Kobiton cloud (a standalone Kobiton portal is reached
	// with the generic provider).
	Kobiton = "kobiton"
)

// FeatureDeviceCloudV1 is the runtime feature of a generator that has the
// device cloud adapters and reads config.appium.provider.options. An older
// generator refuses the script when it is scheduled, instead of failing
// every session on a provider name it does not know.
const FeatureDeviceCloudV1 = "device_cloud_v1"

// cloudProviders names the providers that are device clouds.
var cloudProviders = []string{BrowserStack, Kobiton}

// IsCloud reports a device cloud's provider name, as Lookup reads it.
func IsCloud(name string) bool {
	provider, err := Lookup(name)
	return err == nil && slices.Contains(cloudProviders, provider.Name())
}

// ConfigOptionsKey is the protocol config key that carries
// config.appium.provider.options.
const ConfigOptionsKey = "appium_provider_options"

// RequestFromConfig reads what a script asks of its provider from the
// appium protocol's config.
func RequestFromConfig(config map[string]any) SessionRequest {
	capabilities, _ := config["appium_capabilities"].(map[string]any)
	options, _ := config[ConfigOptionsKey].(map[string]any)
	video, _ := config["appium_evidence_video"].(bool)
	device, err := DeviceEntryFromConfig(config)
	if err != nil {
		// Plan refuses it; without one the session would open any device.
		device = DeviceEntry{Index: -1}
	}
	return SessionRequest{
		ServerURL:    protocol.ConfigString(config, "appium_server_url"),
		Capabilities: capabilities,
		Options:      options,
		App:          appFromConfig(config),
		Device:       device,
		Video:        video,
	}
}

// Binder is a provider that serves a session's evidence through its own
// API. Bind returns it holding the run's credentials (the user info of the
// server URL) and target policy; the registry's own value holds neither.
type Binder interface {
	Bind(request SessionRequest, policyHosts []string) (Provider, error)
}

// ShellProvider is a provider whose sessions may run adb shell commands
// (mobile: shell). A source that needs the shell is still probed, and
// dropped when the server refuses it.
type ShellProvider interface {
	AllowsShell() bool
}

// AllowsShell reports whether the provider's sessions may be asked for adb
// shell commands.
func AllowsShell(provider Provider) bool {
	shell, ok := provider.(ShellProvider)
	return ok && shell.AllowsShell()
}

// templated reports a value that still holds a {{...}} reference, whose
// final text only the run knows.
func templated(text string) bool { return strings.Contains(text, "{{") }

// secretReference is the only reference the run resolves in the Appium
// settings (engine resolveProtoConfigSecrets).
var secretReference = regexp.MustCompile(`\{\{\s*secret\.[^{}]+\}\}`)

// UnresolvedOption names an option that still holds a reference once the
// run has resolved its settings; empty when none does. Sending it would
// ask the cloud for a device or a build literally named {{...}}.
func UnresolvedOption(options map[string]any) string {
	for _, key := range slices.Sorted(maps.Keys(options)) {
		if text, _ := options[key].(string); templated(text) {
			return key
		}
	}
	return ""
}

// writtenCapability returns what the script wrote for a capability under
// any of the names, however it spelled it: bare, with the appium: prefix,
// or inside appium:options. A provider option is not added over one.
func writtenCapability(capabilities map[string]any, names ...string) (any, bool) {
	options, _ := capabilities["appium:options"].(map[string]any)
	for _, name := range names {
		for _, value := range []any{capabilities[name], capabilities["appium:"+name], options[name]} {
			if text, isText := value.(string); value != nil && (!isText || strings.TrimSpace(text) != "") {
				return value, true
			}
		}
	}
	return nil, false
}

// checkHub refuses a device cloud server URL that is not https on one of
// the cloud's own hub hosts, or that names no credentials: the same user
// info is sent to the cloud's API, so it must be that cloud's. A part that
// holds an unresolved {{...}} reference is left for the run to check.
func checkHub(provider, raw string, hosts []string) error {
	trimmed := strings.TrimSpace(raw)
	scheme, rest, ok := strings.Cut(trimmed, "://")
	if !ok {
		if templated(trimmed) {
			return nil
		}
		return fmt.Errorf("the %s server_url must be an https URL", provider)
	}
	if !strings.EqualFold(scheme, "https") {
		return fmt.Errorf("the %s server_url must use https: it carries the account's credentials", provider)
	}
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	at := strings.LastIndex(authority, "@")
	host := authority[at+1:]
	if !templated(host) {
		name, port, hasPort := strings.Cut(host, ":")
		if !slices.Contains(hosts, strings.ToLower(name)) || hasPort && port != "443" {
			return fmt.Errorf("the %s server_url must be on %s; use the generic provider for another Appium server", provider, strings.Join(hosts, " or "))
		}
	}
	if templated(authority) {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("the %s server_url is not a valid URL", provider)
	}
	password, _ := parsed.User.Password()
	if parsed.User.Username() == "" || password == "" {
		return fmt.Errorf("the %s server_url needs the account's user name and access key as user info: https://{{secret.USER}}:{{secret.KEY}}@%s/wd/hub", provider, hosts[0])
	}
	return nil
}

// optionKind is the type of one provider option.
type optionKind int

const (
	optionText optionKind = iota
	optionSwitch
	optionChoice
	optionSeconds
)

// optionSpec is one key of config.appium.provider.options.
type optionSpec struct {
	kind    optionKind
	choices []string
	// maximum bounds an optionSeconds value (from 1).
	maximum int
}

// maxOptionRunes bounds a text option; no provider documents a limit.
const maxOptionRunes = 255

// checkOptions refuses an option the provider does not have or a value of
// the wrong type, naming the option. A value that holds a {{secret.NAME}}
// reference is checked when the run has resolved it; no other reference is
// resolved here, so it is refused.
func checkOptions(provider string, options map[string]any, specs map[string]optionSpec) error {
	for _, key := range slices.Sorted(maps.Keys(options)) {
		spec, known := specs[key]
		if !known {
			return fmt.Errorf("the %s device provider has no option %q: use %s", provider, key, strings.Join(slices.Sorted(maps.Keys(specs)), ", "))
		}
		value := options[key]
		if value == nil {
			continue
		}
		text, isText := value.(string)
		if isText && templated(text) {
			if templated(secretReference.ReplaceAllString(text, "")) {
				return fmt.Errorf("%s option %s holds a reference that is not resolved here: only {{secret.NAME}} is", provider, key)
			}
			continue
		}
		switch spec.kind {
		case optionText:
			if !isText || strings.TrimSpace(text) == "" {
				return fmt.Errorf("%s option %s must be text", provider, key)
			}
			if utf8.RuneCountInString(text) > maxOptionRunes || strings.IndexFunc(text, unicode.IsControl) >= 0 {
				return fmt.Errorf("%s option %s must be one line of at most %d characters", provider, key, maxOptionRunes)
			}
		case optionChoice:
			if !isText || choice(spec.choices, text) == "" {
				return fmt.Errorf("%s option %s must be one of %s", provider, key, strings.Join(spec.choices, ", "))
			}
		case optionSwitch:
			if _, ok := switchValue(value); !ok {
				return fmt.Errorf("%s option %s must be true or false", provider, key)
			}
		case optionSeconds:
			if seconds, ok := wholeNumber(value); !ok || seconds < 1 || seconds > spec.maximum {
				return fmt.Errorf("%s option %s must be a whole number of seconds from 1 to %d", provider, key, spec.maximum)
			}
		}
	}
	return nil
}

// optionString is a text option, trimmed; empty when unset.
func optionString(options map[string]any, key string) string {
	text, _ := options[key].(string)
	return strings.TrimSpace(text)
}

// choice is the listed choice text names, whatever its case; empty when it
// names none.
func choice(choices []string, text string) string {
	for _, option := range choices {
		if strings.EqualFold(option, strings.TrimSpace(text)) {
			return option
		}
	}
	return ""
}

// switchValue reads a switch: a boolean, or the text a resolved reference
// leaves.
func switchValue(value any) (on, ok bool) {
	switch typed := value.(type) {
	case bool:
		return typed, true
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

// wholeNumber reads a whole number: JSON's float64, an int, or the text a
// resolved reference leaves.
func wholeNumber(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		if typed != float64(int32(typed)) {
			return 0, false
		}
		return int(typed), true
	case string:
		number, err := strconv.Atoi(strings.TrimSpace(typed))
		return number, err == nil
	}
	return 0, false
}

// sessionID reads a provider's session id: letters, digits, "-" and "_"
// only, since it goes into API paths and the run report; empty otherwise.
func sessionID(value any) string {
	var text string
	switch typed := value.(type) {
	case string:
		text = strings.TrimSpace(typed)
	case float64:
		if typed == float64(int64(typed)) {
			text = strconv.FormatInt(int64(typed), 10)
		}
	case int:
		text = strconv.Itoa(typed)
	case int64:
		text = strconv.FormatInt(typed, 10)
	}
	if text == "" || len(text) > maxFieldRunes {
		return ""
	}
	for _, char := range text {
		if (char < '0' || char > '9') && (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && char != '-' && char != '_' {
			return ""
		}
	}
	return text
}
