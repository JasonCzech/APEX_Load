// Package deviceprovider turns a device observer script's provider choice
// into the Appium session to open, and reads back which device the session
// got. A provider is where the device lives: an Appium server the script
// names (generic), a lab device or emulator next to the generator (local),
// or a device cloud (browserstack, kobiton). It depends on neither the
// engine nor the API; the appium protocol and the DSL validator use it.
package deviceprovider

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// Provider names a script may set as config.appium.provider.name.
const (
	// Generic sends the script's server URL and capabilities as they are, on
	// iOS with a longer newCommandTimeout unless the script writes one; it is
	// also the provider when the script names none.
	Generic = "generic"
	// Local is an Appium server, emulator or simulator the lab owner runs
	// next to the generator. The generator starts none of them; the session
	// is marked local so device sources that need local access (adb) may be
	// tried.
	Local = "local"
)

// FeatureDeviceObserverV1 is the runtime feature of a generator whose
// appium protocol understands the device observer program's keys
// (config.appium.provider and later ones). A script that uses one requires
// it, so an older generator refuses the script instead of ignoring the key.
const FeatureDeviceObserverV1 = "device_observer_v1"

// SessionRequest is what a script asks of its provider: the Appium server
// URL and capabilities it wrote and the provider's options.
type SessionRequest struct {
	ServerURL    string
	Capabilities map[string]any
	Options      map[string]any
	// App is config.appium.app.
	App App
	// Device is the session's entry of config.appium.devices.
	Device DeviceEntry
	// Video: the run keeps the session's screen recording, so a provider
	// that records sessions itself must record this one.
	Video bool
}

// SessionPlan is the session to open: the server URL and the capabilities,
// the provider's defaults with the script's own capabilities over them.
type SessionPlan struct {
	ServerURL    string
	Capabilities map[string]any
}

// Provider plans a device session and reads back which device it got.
type Provider interface {
	// Name is the provider's config.appium.provider.name.
	Name() string
	// ValidateOptions checks config.appium.provider.options before a run.
	ValidateOptions(options map[string]any) error
	// Plan builds the session to open from the script's request.
	Plan(request SessionRequest) (SessionPlan, error)
	// Describe reads the device and session the server allocated from the
	// capabilities it answered with.
	Describe(sessionID string, returned map[string]any) SessionRecord
}

var registry = map[string]Provider{
	Generic:      appiumServer{name: Generic},
	Local:        appiumServer{name: Local},
	BrowserStack: browserStack{},
	Kobiton:      kobiton{},
}

// Names lists the providers a script may name, sorted.
func Names() []string {
	return slices.Sorted(maps.Keys(registry))
}

// nameSpace is the space Lookup trims around a provider name: the ASCII
// space, tab, line feed, form feed and carriage return, exactly what the
// DSL schema's pattern for config.appium.provider.name allows, so the two
// accept the same names (a vertical tab or a no-break space is refused).
const nameSpace = " \t\n\f\r"

// Lookup returns the named provider; an empty name is Generic. The name is
// trimmed of nameSpace and its ASCII letters case-folded. A name with any
// other character is refused before folding, as the DSL schema's pattern
// refuses it: Unicode folding would map "İ" (U+0130) or the Kelvin sign to
// an ASCII letter. A name no provider has is an error, never a fallback.
func Lookup(name string) (Provider, error) {
	trimmed := strings.Trim(name, nameSpace)
	normalized := trimmed
	if isASCII(trimmed) {
		normalized = strings.ToLower(trimmed)
	}
	if normalized == "" {
		normalized = Generic
	}
	provider, ok := registry[normalized]
	if !ok {
		return nil, fmt.Errorf("unknown device provider %q: use one of %s", name, strings.Join(Names(), ", "))
	}
	return provider, nil
}

func isASCII(text string) bool {
	for index := 0; index < len(text); index++ {
		if text[index] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// MergeCapabilities returns the provider's defaults with the script's own
// capabilities over them, key by key: what the script wrote always wins,
// but a blank text is not an answer to a default.
func MergeCapabilities(defaults, script map[string]any) map[string]any {
	merged := make(map[string]any, max(len(defaults), len(script)))
	maps.Copy(merged, defaults)
	for key, value := range script {
		if text, isText := value.(string); isText && strings.TrimSpace(text) == "" {
			if _, hasDefault := defaults[key]; hasDefault {
				continue
			}
		}
		merged[key] = value
	}
	return merged
}

// appiumServer is a provider that adds next to nothing to the session: the
// script's Appium server opens it as written, on iOS with a longer
// newCommandTimeout (iosDefaults). Generic and Local differ only in name.
type appiumServer struct {
	name string
}

func (p appiumServer) Name() string { return p.name }

func (p appiumServer) AllowsShell() bool { return p.name == Local }

func (p appiumServer) ValidateOptions(options map[string]any) error {
	if len(options) == 0 {
		return nil
	}
	keys := slices.Collect(maps.Keys(options))
	sort.Strings(keys)
	return fmt.Errorf("the %s device provider takes no options (got %s)", p.name, strings.Join(keys, ", "))
}

func (p appiumServer) Plan(request SessionRequest) (SessionPlan, error) {
	if err := p.ValidateOptions(request.Options); err != nil {
		return SessionPlan{}, err
	}
	request, err := request.onDevice(p.name)
	if err != nil {
		return SessionPlan{}, err
	}
	if AsksForIOS(request.Capabilities) {
		request.Capabilities = withoutBlankUDIDs(request.Capabilities)
	}
	return SessionPlan{ServerURL: request.ServerURL, Capabilities: MergeCapabilities(mergeDefaults(iosDefaults(request.Capabilities), planApp(request)), request.Capabilities)}, nil
}

func (p appiumServer) Describe(_ string, returned map[string]any) SessionRecord {
	record := DescribeDevice(returned)
	record.Provider = p.name
	return record
}
