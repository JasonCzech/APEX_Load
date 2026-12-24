package deviceprovider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FeatureDeviceAppV1 is the runtime feature of a generator that reads
// config.appium.app. An older one would open the session without the app
// the script names, so it refuses the script when it is scheduled.
const FeatureDeviceAppV1 = "device_app_v1"

// ConfigAppKey is the protocol config key that carries config.appium.app:
// ref, id, version and build. The controller has already turned an app file
// into its uploaded reference.
const ConfigAppKey = "appium_app"

// Where an app's version and build came from, first hit first: the
// provider's own session details, a package query on the device, what the
// script declares, or nowhere.
const (
	AppSourceProvider = "provider"
	AppSourceDevice   = "device"
	AppSourceDeclared = "declared"
	AppSourceUnknown  = "unknown"
)

// Bounds of the config.appium.app fields; maxAppRefLabelRunes bounds a
// reference as a report shows it.
const (
	MaxAppRefRunes      = 1024
	MaxAppIDRunes       = 128
	MaxAppVersionRunes  = 64
	maxAppRefLabelRunes = 256
)

// App is the app a script asks its device sessions to run.
type App struct {
	// Ref is a provider app reference, or a path or URL the Appium server
	// can read.
	Ref string
	// ID is the bundle id or package name.
	ID string
	// Version and Build are what the script declares.
	Version string
	Build   string
}

// appFromConfig reads config.appium.app from the protocol's config.
func appFromConfig(config map[string]any) App {
	fields, _ := config[ConfigAppKey].(map[string]any)
	read := func(key string) string {
		text, _ := fields[key].(string)
		return strings.TrimSpace(text)
	}
	return App{Ref: read("ref"), ID: read("id"), Version: read("version"), Build: read("build")}
}

// HoldsAppFile reports a config whose app file was not replaced by its
// uploaded reference.
func HoldsAppFile(config map[string]any) bool {
	fields, _ := config[ConfigAppKey].(map[string]any)
	_, held := fields["file"]
	return held
}

// appID is the shape of an iOS bundle id or an Android package name.
var appID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Validate checks the app's fields before a run, naming the field.
func (a App) Validate() error {
	if err := appText("ref", a.Ref, MaxAppRefRunes); err != nil {
		return err
	}
	if templated(secretReference.ReplaceAllString(a.Ref, "")) {
		return errors.New("ref holds a reference that is not resolved here: only {{secret.NAME}} is")
	}
	for _, field := range []struct {
		name, text string
		limit      int
	}{{"id", a.ID, MaxAppIDRunes}, {"version", a.Version, MaxAppVersionRunes}, {"build", a.Build, MaxAppVersionRunes}} {
		if templated(field.text) {
			return fmt.Errorf("%s must be plain text: the run report shows it, so no {{...}} reference is resolved in it", field.name)
		}
		if err := appText(field.name, field.text, field.limit); err != nil {
			return err
		}
	}
	if a.ID != "" && !appID.MatchString(strings.TrimSpace(a.ID)) {
		return errors.New("id must be a bundle id or package name, such as com.example.shop")
	}
	return nil
}

func appText(name, text string, limit int) error {
	if utf8.RuneCountInString(text) > limit || !utf8.ValidString(text) || strings.IndexFunc(text, unicode.IsControl) >= 0 {
		return fmt.Errorf("%s must be one line of at most %d characters", name, limit)
	}
	return nil
}

// checkAppRef refuses a reference a device cloud would not know, before a
// session is spent on it.
func checkAppRef(provider, ref string, shape *regexp.Regexp, hint string) error {
	if ref == "" || templated(ref) || shape.MatchString(ref) {
		return nil
	}
	return fmt.Errorf("the %s app ref must be %s", provider, hint)
}

// planApp makes the script's app the session's appium:app, unless its own
// capabilities already name one: what the script wrote there wins.
func planApp(request SessionRequest) map[string]any {
	if request.App.Ref == "" || appCapability(request.Capabilities) != "" {
		return nil
	}
	return map[string]any{"appium:app": request.App.Ref}
}

// appCapability is the app the capabilities name, however they spell it.
func appCapability(capabilities map[string]any) string {
	for _, value := range []any{firstWritten(capabilities, "app"), capabilities["kobiton:app"]} {
		if text, _ := value.(string); strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	return ""
}

func firstWritten(capabilities map[string]any, names ...string) any {
	value, _ := writtenCapability(capabilities, names...)
	return value
}

// SessionApp is the app a session of this request opens: the script's own
// capabilities, then config.appium.app. When the two name different apps
// (another reference or another id), the declared version and build are the
// other one's and are dropped.
func SessionApp(request SessionRequest) App {
	app, named := request.App, CapabilityApp(request.Capabilities)
	if named.Ref != "" {
		if app.Ref != "" && app.Ref != named.Ref {
			app.Version, app.Build = "", ""
		}
		app.Ref = named.Ref
	}
	if named.ID != "" {
		if app.ID != "" && app.ID != named.ID {
			app.Version, app.Build = "", ""
		}
		app.ID = named.ID
	}
	return app
}

// AppIDCapabilities are the capabilities that name the app on a platform
// (without the appium: prefix), first hit first. An Android package names no
// iOS app.
func AppIDCapabilities(platform string) []string {
	if strings.EqualFold(platform, "ios") {
		return []string{"bundleId"}
	}
	return []string{"appPackage", "bundleId"}
}

// CapabilityApp is the reference and id of the app the capabilities name.
func CapabilityApp(capabilities map[string]any) App {
	app := App{Ref: appCapability(capabilities)}
	for _, name := range AppIDCapabilities(requestedText(capabilities, "platformName")) {
		if id, _ := firstWritten(capabilities, name).(string); strings.TrimSpace(id) != "" {
			app.ID = strings.TrimSpace(id)
			break
		}
	}
	return app
}

// IsProviderAppRef reports a reference that a device cloud gave an app,
// which AppRefLabel leaves whole.
func IsProviderAppRef(ref string) bool {
	return strings.HasPrefix(ref, "bs://") || strings.HasPrefix(ref, "kobiton-store:")
}

// AppRefLabel is an app reference as a report or an error may show it: a
// URL without its user info, query and fragment, which can hold a
// credential or a signature, a path as its file name, and a provider's own
// reference as it is.
func AppRefLabel(ref string) string {
	ref = strings.TrimSpace(ref)
	scheme, address, isURL := strings.Cut(ref, "://")
	if isURL = isURL && !strings.ContainsAny(scheme, `:/\@?#`); !isURL {
		address = ref
	}
	if isURL && !strings.EqualFold(scheme, "file") {
		return cleanFieldTo(scheme+"://"+publicURLAddress(address), maxAppRefLabelRunes)
	}
	if isURL || !isLocalPath(ref) {
		address = publicAddress(address)
	}
	// The file name is all a report needs of a path.
	address = strings.TrimRight(strings.ReplaceAll(address, `\`, "/"), "/")
	if address == "" {
		return ""
	}
	return cleanFieldTo(path.Base(address), maxAppRefLabelRunes)
}

// isLocalPath reports a path that is not the address of a server: there
// "@", "?" and "#" belong to the file name. "builds/shop.apk" could be
// either, so it is not one.
func isLocalPath(ref string) bool {
	ref = strings.ReplaceAll(ref, `\`, "/")
	drive := len(ref) > 2 && ref[1:3] == ":/"
	return drive || strings.HasPrefix(ref, "./") || strings.HasPrefix(ref, "../") || strings.HasPrefix(ref, "~/") ||
		strings.HasPrefix(ref, "/") && !strings.HasPrefix(ref, "//")
}

const hiddenAddress = "(hidden)"

// publicAddress is what may be shown of an address without its scheme. All
// up to the last "@" can be a password, which may hold any character, and
// all from the first "?" or "#" a token. Where the two overlap it cannot
// tell which it is, and shows nothing.
func publicAddress(address string) string {
	start := strings.LastIndex(address, "@") + 1
	end := strings.IndexAny(address, "?#")
	switch {
	case end < 0:
		return address[start:]
	case end < start:
		return hiddenAddress
	}
	return address[start:end]
}

// publicURLAddress is publicAddress for a URL whose host is shown, so it
// must be the right one. An "@" after the first "/", "?" or "#" can end a
// password or belong to the path or the query: it is the latter only behind
// a plain host name.
func publicURLAddress(address string) string {
	start := strings.IndexAny(address+"/", "/?#")
	host, rest := address[:start], address[start:]
	end := strings.IndexAny(rest+"?", "?#")
	urlPath := rest[:end]
	if !strings.Contains(rest, "@") {
		return host[strings.LastIndex(host, "@")+1:] + urlPath
	}
	// A path may name a scope ("/@scope/"); any other "@", or a ":", can be
	// part of an address with a credential within the path.
	scoped := strings.ReplaceAll(urlPath, "/@", "/")
	if !isHostName(host) || strings.ContainsAny(scoped, "@:") {
		return hiddenAddress
	}
	return host + urlPath
}

// isHostName reports a plain dotted name or IPv4 address. A name without a
// dot could as well be the start of a token.
func isHostName(host string) bool {
	return strings.Contains(host, ".") && strings.Trim(strings.ToLower(host), "abcdefghijklmnopqrstuvwxyz0123456789.-") == ""
}

// AppFile is an app file to upload: Open streams it, and the upload checks
// the size and SHA-256 as it goes.
type AppFile struct {
	Name   string
	Size   int64
	SHA256 string
	Open   func() (io.ReadCloser, error)
}

// AppUploader is a provider that stores apps itself. The device cloud
// adapters have it once bound to a run (Binder).
type AppUploader interface {
	// UploadApp streams the file to the provider and returns the reference
	// a session names it by, once the provider can open it. Its error holds
	// neither a credential nor a link.
	UploadApp(ctx context.Context, file AppFile) (string, error)
}

var (
	_ AppUploader = browserStackSessions{}
	_ AppUploader = kobitonSessions{}
)

// AppVersionNamer is a provider whose session details name the version of
// the app it opened, if not at once.
type AppVersionNamer interface{ NamesAppVersions() }

// TakesAppUploads reports a provider that APEX can upload an app file to.
func TakesAppUploads(name string) bool { return IsCloud(name) }

// AppFileExtension is the file name's extension when an app file may have
// it (.apk or .ipa), else empty.
func AppFileExtension(name string) string {
	switch extension := strings.ToLower(path.Ext(strings.TrimSpace(name))); extension {
	case ".apk", ".ipa":
		return extension
	}
	return ""
}

// AppFileError is an upload that ended because of the script's own app file,
// not because of the provider or its account.
type AppFileError string

func (e AppFileError) Error() string { return string(e) }

// errAppFileChanged is a stored file that is not the one the script names.
const errAppFileChanged AppFileError = "the stored app file is not the one the script names (its size or SHA-256 differs): select the file again"

// verifiedFile streams an app file and withholds its last bytes unless the
// whole file has the size and SHA-256 the script recorded, so a provider
// never receives a complete file that is another one.
type verifiedFile struct {
	source io.Reader
	digest hash.Hash
	want   string
	left   int64
	err    error
}

func newVerifiedFile(source io.Reader, file AppFile) *verifiedFile {
	return &verifiedFile{source: source, digest: sha256.New(), want: strings.ToLower(strings.TrimPrefix(file.SHA256, "sha256:")), left: file.Size}
}

func (v *verifiedFile) Read(p []byte) (int, error) {
	if v.err != nil {
		return 0, v.err
	}
	if v.left <= 0 {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if int64(len(p)) > v.left {
		p = p[:v.left]
	}
	n, err := v.source.Read(p)
	v.digest.Write(p[:n])
	v.left -= int64(n)
	switch {
	case v.left == 0:
		var extra [1]byte
		if more, _ := io.ReadFull(v.source, extra[:]); more > 0 || hex.EncodeToString(v.digest.Sum(nil)) != v.want {
			v.err = errAppFileChanged
			return 0, v.err
		}
		return n, nil
	case errors.Is(err, io.EOF):
		v.err = errAppFileChanged
		return 0, v.err
	case err != nil:
		v.err = errors.New("the stored app file could not be read")
		return 0, v.err
	}
	return n, nil
}

// checkAppFile refuses a file no provider is sent.
func checkAppFile(file AppFile) error {
	if AppFileExtension(file.Name) == "" {
		return AppFileError("the app file must be an .apk or .ipa")
	}
	if file.Size <= 0 || file.Open == nil {
		return errAppFileChanged
	}
	return nil
}

// WithDeclaredApp settles the record's app: what the provider or the
// device answered stays, else the declared version and build, else the
// version is unknown. A session that names no app gets no source.
func (r SessionRecord) WithDeclaredApp(app App) SessionRecord {
	if r.AppID == "" {
		r.AppID = cleanFieldTo(app.ID, MaxAppIDRunes)
	}
	if r.AppSource == AppSourceProvider || r.AppSource == AppSourceDevice {
		return r
	}
	r.AppVersion, r.AppBuild, r.AppSource = cleanField(app.Version), cleanField(app.Build), ""
	switch {
	case r.AppVersion != "" || r.AppBuild != "":
		r.AppSource = AppSourceDeclared
	case r.AppID != "" || app.Ref != "":
		r.AppSource = AppSourceUnknown
	}
	return r
}

// WithAppBuild records the version and build a better source answered;
// with neither the record stays as it was.
func (r SessionRecord) WithAppBuild(source, version, build string) SessionRecord {
	version, build = cleanField(version), cleanField(build)
	if version == "" && build == "" {
		return r
	}
	r.AppVersion, r.AppBuild, r.AppSource = version, build, source
	return r
}

func appSource(text string) string {
	switch text {
	case AppSourceProvider, AppSourceDevice, AppSourceDeclared, AppSourceUnknown:
		return text
	}
	return ""
}

// AppFromProtocolConfig is the app a session of the appium protocol's
// config opens.
func AppFromProtocolConfig(config map[string]any) App { return SessionApp(RequestFromConfig(config)) }
