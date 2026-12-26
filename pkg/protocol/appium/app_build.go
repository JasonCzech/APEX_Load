package appium

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// checkApp refuses an app the run did not settle before the session opens.
func checkApp(config map[string]any, app deviceprovider.App) error {
	if deviceprovider.HoldsAppFile(config) {
		return errors.New("config.appium.app.file was not uploaded to the device provider: only a run or debug session the controller starts uploads it, so set config.appium.app.ref here")
	}
	if strings.Contains(app.Ref, "{{") {
		return errors.New("config.appium.app.ref holds a reference the run could not resolve")
	}
	return nil
}

// appUnderTest is the bundle id or package the session's app build is
// about: what the capabilities or the script name, else, in a session that
// installs an app and starts it, the app found in front as it opened.
func (a *Appium) appUnderTest() string {
	if id := a.capabilityApp(); id != "" {
		return id
	}
	if a.app.ID != "" {
		return a.app.ID
	}
	if !a.opensInstalledApp() {
		return ""
	}
	for _, app := range []string{a.openedApp, a.record.AppPackage} {
		if app = strings.TrimSpace(app); app != "" && (a.launchPlatform() != "android" || mayBeTheInstalledApp(app)) {
			return app
		}
	}
	return ""
}

// neverTheInstalledApp are packages Appium itself brings to the front, or
// that a device shows when the installed app did not start.
var neverTheInstalledApp = []string{"io.appium.settings", "com.android.settings"}

// mayBeTheInstalledApp reports a package that can be the app an Android
// session installed and started.
func mayBeTheInstalledApp(pkg string) bool {
	return openedAndroidApp(pkg) && !slices.Contains(neverTheInstalledApp, strings.TrimSpace(pkg))
}

// iosAppListTimeout bounds the list of an iPad's apps. Appium runs one command
// at a time and the iPad may take up to two minutes to list them, so a shorter
// wait would leave the first step queued behind it, inside its measured time.
const iosAppListTimeout = 2 * time.Minute

// identifyApp settles which build of the app the session runs, first hit
// first: the provider's session details (completeRecord has added them), a
// package query on a local Android device or the list of the apps on an
// iPad of the script's own server, then what the script declares. A version
// the script declares is not taken for an iPad that may keep an older build
// (deviceprovider.IOSKeepsInstalledApp).
func (a *Appium) identifyApp(ctx context.Context, record, previous deviceprovider.SessionRecord) deviceprovider.SessionRecord {
	app := a.app
	app.ID = a.appUnderTest()
	// An app file alone names no bundle id: the one in front is its app.
	listsApps := a.ownIOS && record.DeviceKind != deviceprovider.DeviceKindSimulator
	if app.ID == "" && listsApps && a.opensInstalledApp() {
		app.ID = a.activeIOSApp(ctx)
	}
	if record.AppSource == "" && previous.AppSource == deviceprovider.AppSourceProvider {
		// A renewed session opened the same reference; the cloud has only
		// not listed it yet.
		record = record.WithAppBuild(previous.AppSource, previous.AppVersion, previous.AppBuild)
	}
	if record.AppSource == "" && a.provider.Name() == deviceprovider.Local && a.launchPlatform() == "android" && validAndroidPackage(app.ID) && !a.samplerRefusedShell() {
		queryCtx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
		defer cancel()
		if out, err := a.shell(queryCtx, "dumpsys", "package", strings.TrimSpace(app.ID)); err == nil {
			version, build := parsePackageBuild(out, strings.TrimSpace(app.ID))
			record = record.WithAppBuild(deviceprovider.AppSourceDevice, version, build)
		}
	}
	// A simulator has no such list, so it is not asked.
	if record.AppSource == "" && listsApps && strings.TrimSpace(app.ID) != "" {
		version, build := a.installedIOSApp(ctx, strings.TrimSpace(app.ID))
		record = record.WithAppBuild(deviceprovider.AppSourceDevice, version, build)
	}
	if record.AppSource == "" && previous.AppSource == deviceprovider.AppSourceDevice && record.DeviceTag != "" && record.DeviceTag == previous.DeviceTag && app.ID == previous.AppID {
		// The same app on the same device; this session's query failed.
		record = record.WithAppBuild(previous.AppSource, previous.AppVersion, previous.AppBuild)
	}
	record = record.WithDeclaredApp(app)
	if record.AppSource == deviceprovider.AppSourceDeclared && a.ownIOS && deviceprovider.IOSKeepsInstalledApp(app, a.capabilities) {
		record.AppVersion, record.AppBuild, record.AppSource = "", "", deviceprovider.AppSourceUnknown
	}
	return record
}

// activeIOSApp is the bundle id of the app in front on an iPad as its session
// opens (mobile: activeAppInfo). Empty without an answer, and for one of
// iPadOS's own or WebDriverAgent, which is in front when the app did not start.
func (a *Appium) activeIOSApp(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
	defer cancel()
	var active struct {
		BundleID any `json:"bundleId"`
	}
	// Apart: a failure here says nothing of the session's other commands.
	if a.driver.apart().execute(ctx, a.session, "mobile: activeAppInfo", nil, &active) != nil {
		return ""
	}
	bundle, _ := active.BundleID.(string)
	bundle = strings.TrimSpace(bundle)
	if strings.HasPrefix(bundle, "com.apple.") || strings.Contains(bundle, "WebDriverAgent") {
		return ""
	}
	return bundle
}

// installedIOSApp asks an iPad which build of the bundle is installed
// (mobile: listApps, which the driver has for real devices only). The answer
// lists the installed apps: only the two version texts of the bundle are read,
// and nothing else of it is kept. Both are empty without an answer: the
// version is then not known, and the session goes on.
func (a *Appium) installedIOSApp(ctx context.Context, bundle string) (version, build string) {
	ctx, cancel := context.WithTimeout(ctx, iosAppListTimeout)
	defer cancel()
	args := []any{map[string]any{"returnAttributes": []string{"CFBundleShortVersionString", "CFBundleVersion"}}}
	var apps map[string]json.RawMessage
	// Apart: a failure here says nothing of the session's other commands.
	if a.driver.apart().execute(ctx, a.session, "mobile: listApps", args, &apps) != nil {
		return "", ""
	}
	var installed struct {
		Version any `json:"CFBundleShortVersionString"`
		Build   any `json:"CFBundleVersion"`
	}
	if json.Unmarshal(apps[bundle], &installed) != nil {
		return "", ""
	}
	version, _ = installed.Version.(string)
	build, _ = installed.Build.(string)
	return version, build
}

// parsePackageBuild reads versionName and versionCode from dumpsys package.
// The first block of the package is the installed one; an updated system
// app's original follows it under "Hidden system packages".
func parsePackageBuild(out, pkg string) (version, build string) {
	inside := false
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Package [") {
			if inside {
				break
			}
			inside = strings.HasPrefix(line, "Package ["+pkg+"]")
			continue
		}
		if !inside {
			continue
		}
		if value, ok := strings.CutPrefix(line, "versionName="); ok && version == "" && value != "null" {
			version = strings.TrimSpace(value)
		}
		if value, ok := strings.CutPrefix(line, "versionCode="); ok && build == "" {
			build, _, _ = strings.Cut(value, " ")
		}
		if version != "" && build != "" {
			break
		}
	}
	return version, build
}

// completeLateRecord asks the device cloud once more about a session it
// did not list while it opened, or listed without the app's version, as the
// virtual user ends: the version and the session's page would otherwise be
// missing.
func (a *Appium) completeLateRecord() {
	completer, ok := a.provider.(deviceprovider.RecordCompleter)
	if !ok || !a.recordIncomplete {
		return
	}
	a.recordIncomplete = false
	parent := a.runHardStop
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, completeRecordTimeout)
	defer cancel()
	if record, err := completer.CompleteRecord(ctx, a.record); err == nil && !record.Equal(a.record) {
		a.record, a.recordPending = record, true
	}
}
