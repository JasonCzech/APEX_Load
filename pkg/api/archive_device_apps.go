package api

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Which app build a run measured (MP1.2). The provenance frozen at Start
// lists what the scripts name; the archive's own provenance adds, once the
// run ended, the version and build its device sessions reported.

// maxRunDeviceApps bounds the apps a run's provenance lists.
const maxRunDeviceApps = 64

// RunArchiveDeviceApp is one app build the run's device sessions opened.
type RunArchiveDeviceApp struct {
	// Groups are the groups that opened it.
	Groups   []string `json:"groups,omitempty"`
	Provider string   `json:"provider,omitempty"`
	AppID    string   `json:"app_id,omitempty"`
	Version  string   `json:"version,omitempty"`
	Build    string   `json:"build,omitempty"`
	// Source says where the version and build came from: "provider",
	// "device", "declared" (the script), or "unknown".
	Source string `json:"source,omitempty"`
	// Ref is the reference the sessions opened, without a URL's user info
	// and query, or a path's file name.
	Ref string `json:"ref,omitempty"`
	// SHA256 is the digest of the app file APEX uploads for the run.
	SHA256 string `json:"sha256,omitempty"`
	// Sessions counts the listed device users whose sessions reported the
	// build; zero on an entry no session confirmed.
	Sessions int `json:"sessions,omitempty"`
}

func (a RunArchiveDeviceApp) sameBuild(b RunArchiveDeviceApp) bool {
	return a.Provider == b.Provider && a.AppID == b.AppID && a.Version == b.Version && a.Build == b.Build && a.Source == b.Source && a.Ref == b.Ref && a.SHA256 == b.SHA256
}

// addRunDeviceApp adds an app, or its group and sessions to the entry that
// already names the build. Apps past maxRunDeviceApps are left out.
func addRunDeviceApp(apps []RunArchiveDeviceApp, app RunArchiveDeviceApp) []RunArchiveDeviceApp {
	for i := range apps {
		if !apps[i].sameBuild(app) {
			continue
		}
		apps[i].Sessions += app.Sessions
		for _, group := range app.Groups {
			if !slices.Contains(apps[i].Groups, group) {
				apps[i].Groups = append(apps[i].Groups, group)
			}
		}
		return apps
	}
	if len(apps) >= maxRunDeviceApps {
		return apps
	}
	return append(apps, app)
}

func cloneRunDeviceApps(apps []RunArchiveDeviceApp) []RunArchiveDeviceApp {
	cloned := slices.Clone(apps)
	for i := range cloned {
		cloned[i].Groups = slices.Clone(cloned[i].Groups)
	}
	return cloned
}

// declaredRunDeviceApps lists the apps the groups' scripts name. A run whose
// compiled scripts were already discarded keeps what its Start froze.
func declaredRunDeviceApps(snapshot *ManagedTest) []RunArchiveDeviceApp {
	var apps []RunArchiveDeviceApp
	compiled := false
	for _, group := range snapshot.Groups {
		if !strings.EqualFold(strings.TrimSpace(group.Protocol), "appium") || group.script == nil {
			continue
		}
		compiled = true
		app, provider := scriptDeviceApp(group)
		if app.Ref == "" && app.ID == "" && app.Version == "" && app.Build == "" && app.SHA256 == "" {
			continue
		}
		record := deviceprovider.SessionRecord{}.WithDeclaredApp(app.App)
		source := record.AppSource
		if source == "" {
			source = deviceprovider.AppSourceUnknown
		}
		apps = addRunDeviceApp(apps, RunArchiveDeviceApp{Groups: []string{group.Name}, Provider: provider, AppID: record.AppID,
			Version: record.AppVersion, Build: record.AppBuild, Source: source, Ref: deviceprovider.AppRefLabel(app.Ref), SHA256: app.SHA256})
	}
	if !compiled && snapshot.initialArchiveProvenance != nil {
		return cloneRunDeviceApps(snapshot.initialArchiveProvenance.DeviceApps)
	}
	return apps
}

type declaredDeviceApp struct {
	deviceprovider.App
	SHA256 string
}

// scriptDeviceApp is the app a group's sessions open and the provider that
// runs them. The digest is a file's that APEX uploads.
func scriptDeviceApp(group TestGroup) (declaredDeviceApp, string) {
	config := engine.ProtocolConfig(group.shippedScript(), nil)
	app := declaredDeviceApp{App: deviceprovider.AppFromProtocolConfig(config)}
	if file, has := deviceAppFile(group.script); has {
		app.SHA256 = file.SHA256
	}
	name, _ := config["appium_provider"].(string)
	if name = strings.ToLower(strings.TrimSpace(name)); name == "" {
		name = deviceprovider.Generic
	}
	return app, name
}

// recordRunDeviceApps adds the versions and builds the archive's device
// sessions reported to the run's provenance, once: the entries that sessions
// confirmed carry their count. Rows that cannot be read leave the declared
// apps as they are, marked incomplete, and the error lets a later refresh
// try again.
func recordRunDeviceApps(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest) error {
	if manifest == nil || record == nil || record.ArchivePath == "" {
		return nil
	}
	groups := manifestRunGroups(manifest)
	if !runHasDeviceObserver(groups) || slices.ContainsFunc(manifest.Provenance.DeviceApps, func(app RunArchiveDeviceApp) bool { return app.Sessions > 0 }) {
		return nil
	}
	manifest.Provenance.DeviceAppsIncomplete = true
	evidence := newMetricSLADeviceEvidence(nil, true, time.Time{}, time.Time{}, time.Second)
	evidence.sessions = newMetricSLADeviceSessions(groups)
	if err := readMetricSLADeviceEvidence(ctx, record.ArchivePath, manifest, evidence); err != nil {
		return fmt.Errorf("read the device sessions' app builds: %w", err)
	}
	if err := readMetricSLADeviceSessions(ctx, record.ArchivePath, manifest, evidence.sessions); err != nil {
		return fmt.Errorf("read the device sessions' app builds: %w", err)
	}
	// Half-read rows would be recorded as all the builds the run opened.
	if fault := cmp.Or(evidence.fault, evidence.sessions.fault); fault != "" {
		return fmt.Errorf("read the device sessions' app builds: %s", fault)
	}
	manifest.DeviceKindNotes = runDeviceKindNotes(evidence.sessions.sessions)
	builds, incomplete := evidence.sessions.sessions.appBuilds()
	apps := sessionRunDeviceApps(manifest.Provenance.DeviceApps, builds)
	manifest.Provenance.DeviceApps = apps
	manifest.Provenance.DeviceAppsIncomplete = incomplete || len(apps) >= maxRunDeviceApps
	return nil
}

// runDeviceKindNotes says which sessions ran on a simulator, or on what was
// not confirmed to be a real device, for those who read only the verdict.
func runDeviceKindNotes(sessions *archiveDeviceSessionAccumulator) []string {
	byText := map[string][]string{}
	for key, row := range sessions.rows {
		if text := deviceKindText(string(row.record.DeviceKind)); text != "" {
			byText[text] = append(byText[text], fmt.Sprintf("%s VUser %d", key.group, key.vuser))
		}
	}
	var notes []string
	for _, text := range slices.Sorted(maps.Keys(byText)) {
		names := byText[text]
		slices.Sort(names)
		notes = append(notes, capitalizeFirst(text)+": "+deviceConditionNames(names)+".")
	}
	return notes
}

// sessionRunDeviceApps is the apps the sessions opened, each with the
// reference and digest its group declared, then the declared apps of groups
// none of whose sessions named an app.
func sessionRunDeviceApps(declared []RunArchiveDeviceApp, sessions []groupBuild) []RunArchiveDeviceApp {
	byGroup := map[string]RunArchiveDeviceApp{}
	for _, app := range declared {
		for _, group := range app.Groups {
			byGroup[group] = app
		}
	}
	var apps []RunArchiveDeviceApp
	seen := map[string]bool{}
	for _, session := range sessions {
		seen[session.group] = true
		base := byGroup[session.group]
		apps = addRunDeviceApp(apps, RunArchiveDeviceApp{Groups: []string{session.group}, Provider: firstNonEmpty(session.provider, base.Provider),
			AppID: firstNonEmpty(session.appID, base.AppID), Version: session.version, Build: session.build, Source: session.source,
			Ref: base.Ref, SHA256: base.SHA256, Sessions: 1})
	}
	for _, app := range declared {
		app.Groups = slices.DeleteFunc(slices.Clone(app.Groups), func(group string) bool { return seen[group] })
		if len(app.Groups) > 0 {
			apps = addRunDeviceApp(apps, app)
		}
	}
	return apps
}

// deviceAppBuildText is a version and build in one phrase ("4.2.0 (120)");
// empty when neither is known.
func deviceAppBuildText(version, build string) string {
	switch {
	case version != "" && build != "":
		return version + " (" + build + ")"
	case build != "":
		return "build " + build
	}
	return version
}

var deviceAppSourceText = map[string]string{
	deviceprovider.AppSourceProvider: "from the provider",
	deviceprovider.AppSourceDevice:   "read from the device",
	deviceprovider.AppSourceDeclared: "declared in the script",
}

// reportedByDevice reports a version and build that a session answered,
// not one the script declares.
func (a RunArchiveDeviceApp) reportedByDevice() bool {
	return a.Source == deviceprovider.AppSourceProvider || a.Source == deviceprovider.AppSourceDevice
}

// sameDeviceApp reports two entries of one app: a group they share opened
// it, or both name the same uploaded file or provider reference. Another
// reference is shown shortened, so two apps can look alike by it.
func sameDeviceApp(a, b RunArchiveDeviceApp) bool {
	return a.AppID == b.AppID && (slices.ContainsFunc(a.Groups, func(group string) bool { return slices.Contains(b.Groups, group) }) ||
		a.SHA256 != "" && a.SHA256 == b.SHA256 || a.Ref == b.Ref && deviceprovider.IsProviderAppRef(a.Ref))
}

// reportedDeviceApps are the builds sessions confirmed, or, when none did,
// the declared ones. What a script declares gives way to what a session of
// the same app reported; of the rest, a version alone gives way to that
// version with a build number, which may be the same build.
func reportedDeviceApps(apps []RunArchiveDeviceApp) []RunArchiveDeviceApp {
	confirmed := slices.ContainsFunc(apps, func(app RunArchiveDeviceApp) bool { return app.Sessions > 0 })
	known := slices.DeleteFunc(slices.Clone(apps), func(app RunArchiveDeviceApp) bool {
		return app.Version == "" && app.Build == "" || confirmed && app.Sessions == 0
	})
	left := slices.DeleteFunc(slices.Clone(known), func(app RunArchiveDeviceApp) bool {
		return !app.reportedByDevice() && slices.ContainsFunc(known, func(other RunArchiveDeviceApp) bool {
			return other.reportedByDevice() && sameDeviceApp(app, other)
		})
	})
	saysLess := func(app, than RunArchiveDeviceApp) bool {
		if than.AppID != app.AppID || app.reportedByDevice() && !than.reportedByDevice() {
			return false
		}
		return app.Version == "" && than.Version != "" && than.Build == app.Build || app.Build == "" && than.Build != "" && than.Version == app.Version
	}
	var out []RunArchiveDeviceApp
	for _, app := range left {
		if slices.ContainsFunc(left, func(other RunArchiveDeviceApp) bool { return saysLess(app, other) }) ||
			slices.ContainsFunc(out, func(have RunArchiveDeviceApp) bool {
				return have.AppID == app.AppID && have.Version == app.Version && have.Build == app.Build
			}) {
			continue
		}
		out = append(out, app)
	}
	return out
}

// differentAppBuild reports two entries that cannot be one build. A part
// that only one of them names says nothing.
func differentAppBuild(a, b RunArchiveDeviceApp) bool {
	return a.Version != "" && b.Version != "" && a.Version != b.Version || a.Build != "" && b.Build != "" && a.Build != b.Build
}

// deviceAppsIncompleteWarning says that DeviceApps may miss a build.
const deviceAppsIncompleteWarning = "The list of app builds may be incomplete: the run had more device sessions or builds than the report follows, or its session records could not all be read."

// deviceAppWarnings says which app ids the run's devices opened in more
// than one build.
func deviceAppWarnings(provenance RunArchiveProvenance) []string {
	builds := map[string][]RunArchiveDeviceApp{}
	var ids []string
	for _, app := range reportedDeviceApps(provenance.DeviceApps) {
		if app.AppID == "" || app.Sessions == 0 {
			continue
		}
		if builds[app.AppID] == nil {
			ids = append(ids, app.AppID)
		}
		builds[app.AppID] = append(builds[app.AppID], app)
	}
	var warnings []string
	for _, id := range ids {
		var texts []string
		differ := false
		for i, app := range builds[id] {
			texts = append(texts, deviceAppBuildText(app.Version, app.Build))
			differ = differ || slices.ContainsFunc(builds[id][:i], func(other RunArchiveDeviceApp) bool { return differentAppBuild(app, other) })
		}
		if differ {
			warnings = append(warnings, fmt.Sprintf("The devices ran different builds of %s: %s. Compare their figures with care.", id, strings.Join(texts, ", ")))
		}
	}
	if provenance.DeviceAppsIncomplete {
		warnings = append(warnings, deviceAppsIncompleteWarning)
	}
	return warnings
}

// runAppVersion is the app version and build a run is listed under. A run
// of several builds lists each as one phrase in the version, with its app
// id when the run opened different apps.
func runAppVersion(apps []RunArchiveDeviceApp) (version, build string) {
	reported := reportedDeviceApps(apps)
	if len(reported) == 1 {
		return reported[0].Version, reported[0].Build
	}
	several := slices.ContainsFunc(reported, func(app RunArchiveDeviceApp) bool { return app.AppID != reported[0].AppID })
	var texts []string
	for _, app := range reported {
		text := deviceAppBuildText(app.Version, app.Build)
		if several && app.AppID != "" {
			text = app.AppID + " " + text
		}
		texts = append(texts, text)
	}
	if len(texts) > 3 {
		texts = append(texts[:3:3], fmt.Sprintf("%d more", len(texts)-3))
	}
	return strings.Join(texts, ", "), ""
}

// runtimeSettingsWithoutDeviceApp is a runtime override without its
// config.appium.app paths, for a comparison of two runs' setup: a run of
// another app build is what such a comparison is for. Nil when the row sets
// nothing else.
func runtimeSettingsWithoutDeviceApp(row *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	if row == nil || row.Appium == nil || row.Appium.App.IsZero() && !slices.ContainsFunc(row.OverrideFields, isDeviceAppOverridePath) {
		return row
	}
	compared := *row
	appium := *row.Appium
	appium.App = dsl.AppiumAppConfig{}
	compared.Appium = &appium
	if len(row.OverrideFields) > 0 {
		compared.OverrideFields = slices.DeleteFunc(slices.Clone(row.OverrideFields), isDeviceAppOverridePath)
		if len(compared.OverrideFields) == 0 {
			return nil
		}
		if !slices.ContainsFunc(compared.OverrideFields, func(path string) bool { return overrideFieldTopSection(path) == "appium" }) {
			compared.Appium = nil
		}
	}
	return &compared
}

func isDeviceAppOverridePath(path string) bool {
	return path == "appium.app" || strings.HasPrefix(path, "appium.app.")
}
