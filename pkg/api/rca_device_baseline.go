package api

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
)

// How the devices of a run, and the app on them, compare with a baseline's.

// maxDeviceModelsNamed bounds the kinds of device a change names for one run.
const maxDeviceModelsNamed = 3

// appBuildRelation is what two records of a run's app say of its build.
type appBuildRelation int

const (
	appBuildUnknown appBuildRelation = iota
	appBuildSame
	appBuildDiffers
)

// relateAppBuilds compares two records by the first of these that both hold:
// the file, the app, then the version and build. A device cloud's reference
// names one upload, so the same one is the same build, and another may be too.
// A version alone does not say that two are one build, for nightly and test
// builds keep theirs.
func relateAppBuilds(a, b RunArchiveDeviceApp) appBuildRelation {
	switch {
	case a.SHA256 != "" && a.SHA256 == b.SHA256:
		return appBuildSame
	case a.AppID != "" && b.AppID != "" && a.AppID != b.AppID, a.SHA256 != "" && b.SHA256 != "":
		return appBuildDiffers
	case differentAppBuild(a, b):
		return appBuildDiffers
	case a.Build != "" && a.Build == b.Build,
		a.Ref == b.Ref && deviceprovider.IsProviderAppRef(a.Ref):
		return appBuildSame
	}
	return appBuildUnknown
}

// compareAppBuilds compares all the builds two runs opened of one app: they
// differ when one of either run is none of the other's, and are the same when
// each has its like there.
func compareAppBuilds(before, after []RunArchiveDeviceApp) appBuildRelation {
	if len(before) == 0 || len(after) == 0 {
		return appBuildUnknown
	}
	out := appBuildSame
	for _, side := range [][2][]RunArchiveDeviceApp{{before, after}, {after, before}} {
		for _, app := range side[0] {
			best := appBuildDiffers
			for _, other := range side[1] {
				switch relateAppBuilds(app, other) {
				case appBuildSame:
					best = appBuildSame
				case appBuildUnknown:
					if best == appBuildDiffers {
						best = appBuildUnknown
					}
				}
			}
			switch {
			case best == appBuildDiffers:
				return appBuildDiffers
			case best == appBuildUnknown:
				out = appBuildUnknown
			}
		}
	}
	return out
}

// deviceAppChanges is where the groups' devices ran another app build than the
// baseline's, joined on the group and the app's id, and what is not known of
// it. The workload, settings and scripts are compared without the app, so
// nothing else says so. The archives' own provenance is read: what the devices
// opened is known only once a run has ended, and an app no session opened says
// nothing of what ran.
func deviceAppChanges(current, baseline *RunArchiveManifest) ([]rca.RunChange, []rca.Limitation) {
	incomplete := baseline.Provenance.DeviceAppsIncomplete || current.Provenance.DeviceAppsIncomplete
	ofGroup := func(apps []RunArchiveDeviceApp, group string) (named, opened []RunArchiveDeviceApp) {
		for _, app := range apps {
			if !slices.Contains(app.Groups, group) {
				continue
			}
			named = append(named, app)
			if app.Sessions > 0 {
				opened = append(opened, app)
			}
		}
		if reported := reportedDeviceApps(opened); len(reported) > 0 {
			opened = reported
		}
		return named, opened
	}
	var changes []rca.RunChange
	var unknown, declared []string
	for _, group := range commonGroups(current, baseline) {
		oldNamed, old := ofGroup(baseline.Provenance.DeviceApps, group)
		nowNamed, now := ofGroup(current.Provenance.DeviceApps, group)
		if len(oldNamed) == 0 && len(nowNamed) == 0 {
			continue
		}
		if len(old) == 0 || len(now) == 0 {
			if sameAppFiles(oldNamed, nowNamed) {
				continue
			}
			unknown = append(unknown, group)
			changes = append(changes, rca.RunChange{Kind: rca.ChangeAppBuild, Scope: group, Before: openedAppText(old), After: openedAppText(now), Versions: untoldAppBuilds(old, now)})
			continue
		}
		for _, pair := range joinAppsByID(old, now) {
			c := rca.RunChange{Kind: rca.ChangeAppBuild, Scope: group, Subject: pair.id, Versions: untoldAppBuilds(pair.before, pair.after)}
			relation := compareAppBuilds(pair.before, pair.after)
			switch {
			case len(pair.before) == 0:
				c.Before, c.After = noneRecorded, openedAppText(pair.after)
			case len(pair.after) == 0:
				c.Before, c.After = openedAppText(pair.before), noneRecorded
			case relation == appBuildSame:
				if onlyDeclaredSame(pair.before, pair.after) {
					declared = append(declared, group)
				}
				continue
			case relation == appBuildUnknown:
				unknown = append(unknown, group)
				c.Before, c.After, c.Versions = rca.ChangeUnrecorded, rca.ChangeUnrecorded, appBuildVersions(pair.before, pair.after)
			default:
				if c.Before, c.After = appBuildTexts(pair.before, pair.after); c.After == "" {
					c.Versions = appBuildVersions(pair.before, pair.after)
				}
			}
			c.Uncertain = c.Before != rca.ChangeUnrecorded && (incomplete || slices.ContainsFunc(slices.Concat(pair.before, pair.after), func(app RunArchiveDeviceApp) bool { return !app.reportedByDevice() }))
			c.Unlisted = incomplete && (len(pair.before) == 0 || len(pair.after) == 0)
			changes = append(changes, c)
		}
	}
	var limitations []rca.Limitation
	if len(unknown) > 0 {
		limitations = append(limitations, rca.Limitation{Code: rca.LimitationAppBuildUnknown, Detail: "what app build the devices ran is not known for both the run and its baseline, so it is not known whether it changed; each new upload of an app of which no version, build number or file tells the build counts as another build, and a cause accepted for one is not accepted for the next (" + namedSome(slices.Compact(unknown)) + ")"})
	}
	if len(declared) > 0 {
		limitations = append(limitations, rca.Limitation{Code: rca.LimitationAppBuildUnknown, Detail: "the app's build is the same in the run and its baseline only by what the script declares, and no device or file confirmed it: an app updated without changing the script is not seen (" + namedSome(slices.Compact(declared)) + ")"})
	}
	if incomplete {
		limitations = append(limitations, rca.Limitation{Code: rca.LimitationDeviceAppsIncomplete, Detail: "the app builds the devices ran may not all be listed for the run or its baseline, so a build only one of them lists may have been in both"})
	}
	return changes, limitations
}

// onlyDeclaredSame reports whether builds found to be the same are so only by
// what a script says of one of them, which stays as it is when the installed app
// is updated: no file, upload or device says it too.
func onlyDeclaredSame(before, after []RunArchiveDeviceApp) bool {
	proved := func(a, b RunArchiveDeviceApp) bool {
		return relateAppBuilds(a, b) == appBuildSame && (a.reportedByDevice() && b.reportedByDevice() || a.SHA256 != "" && a.SHA256 == b.SHA256 || a.Ref == b.Ref && deviceprovider.IsProviderAppRef(a.Ref))
	}
	for _, side := range [][2][]RunArchiveDeviceApp{{before, after}, {after, before}} {
		for _, app := range side[0] {
			if !slices.ContainsFunc(side[1], func(other RunArchiveDeviceApp) bool { return proved(app, other) }) {
				return true
			}
		}
	}
	return false
}

// commonGroups lists the groups two runs both have.
func commonGroups(current, baseline *RunArchiveManifest) []string {
	is := groupsByName(startProvenance(current).Groups)
	return slices.DeleteFunc(slices.Sorted(maps.Keys(groupsByName(startProvenance(baseline).Groups))), func(name string) bool {
		_, both := is[name]
		return !both
	})
}

// sameAppFiles reports whether two runs were given the same app files.
func sameAppFiles(before, after []RunArchiveDeviceApp) bool {
	given := func(apps, in []RunArchiveDeviceApp) bool {
		return len(apps) > 0 && !slices.ContainsFunc(apps, func(a RunArchiveDeviceApp) bool {
			return a.SHA256 == "" || !slices.ContainsFunc(in, func(b RunArchiveDeviceApp) bool { return a.SHA256 == b.SHA256 })
		})
	}
	return given(before, after) && given(after, before)
}

type appPair struct {
	id            string
	before, after []RunArchiveDeviceApp
}

// joinAppsByID pairs the apps of two runs of a group by id. Those only one of
// them opened are one pair, for one took the other's place; and where a record
// has no id, all are. Records of one file are of one app, whatever package was in
// front as its session opened: the ID most sessions gave names it.
func joinAppsByID(before, after []RunArchiveDeviceApp) []appPair {
	has := func(apps []RunArchiveDeviceApp, id string) bool {
		return slices.ContainsFunc(apps, func(app RunArchiveDeviceApp) bool { return app.AppID == id })
	}
	if has(before, "") || has(after, "") {
		return []appPair{{before: before, after: after}}
	}
	before, after = oneAppPerFile(before, after)
	byID, rest := map[string]*appPair{}, appPair{}
	for i, apps := range [][]RunArchiveDeviceApp{before, after} {
		for _, app := range apps {
			pair := &rest
			if has(before, app.AppID) && has(after, app.AppID) {
				if pair = byID[app.AppID]; pair == nil {
					pair = &appPair{id: app.AppID}
					byID[app.AppID] = pair
				}
			}
			if i == 0 {
				pair.before = append(pair.before, app)
			} else {
				pair.after = append(pair.after, app)
			}
		}
	}
	var out []appPair
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		out = append(out, *byID[id])
	}
	if len(rest.before)+len(rest.after) > 0 {
		out = append(out, rest)
	}
	return out
}

// oneAppPerFile gives the records of one file one app ID.
func oneAppPerFile(before, after []RunArchiveDeviceApp) (_, _ []RunArchiveDeviceApp) {
	sessions := map[string]map[string]int{}
	for _, app := range slices.Concat(before, after) {
		if app.SHA256 == "" {
			continue
		}
		if sessions[app.SHA256] == nil {
			sessions[app.SHA256] = map[string]int{}
		}
		sessions[app.SHA256][app.AppID] += app.Sessions
	}
	rename := func(apps []RunArchiveDeviceApp) []RunArchiveDeviceApp {
		apps = slices.Clone(apps)
		for i := range apps {
			ids := sessions[apps[i].SHA256]
			for _, id := range slices.Sorted(maps.Keys(ids)) {
				if have := apps[i].AppID; ids[id] > ids[have] || ids[id] == ids[have] && id < have {
					apps[i].AppID = id
				}
			}
		}
		return apps
	}
	return rename(before), rename(after)
}

// openedAppText names the builds of apps, or says they are not known.
func openedAppText(apps []RunArchiveDeviceApp) string {
	if len(apps) == 0 {
		return rca.ChangeUnrecorded
	}
	return firstNonEmpty(deviceAppBuildText(runAppVersion(apps)), appNames(apps), rca.ChangeUnrecorded)
}

// appBuildTexts names two sets of builds that differ by their version and, where
// that does not tell them apart, by the app or its file; both are empty when
// nothing printed does.
func appBuildTexts(before, after []RunArchiveDeviceApp) (string, string) {
	a, b := deviceAppBuildText(runAppVersion(before)), deviceAppBuildText(runAppVersion(after))
	if x, y := appNames(before), appNames(after); x != y && x != "" && y != "" {
		a, b = strings.TrimSpace(x+" "+a), strings.TrimSpace(y+" "+b)
	}
	if a == b || a == "" || b == "" {
		a, b = joinNonEmpty(a, appFiles(before)), joinNonEmpty(b, appFiles(after))
	}
	if a == b || a == "" || b == "" {
		return "", ""
	}
	return a, b
}

// untoldAppBuilds is appBuildVersions where a run opened an app and no version, build or
// file says which one it was, and empty otherwise, for those tell it from the next. A
// device cloud gives each upload another reference, so a build that only that names is
// another one each time it is uploaded.
func untoldAppBuilds(before, after []RunArchiveDeviceApp) string {
	if len(after) == 0 || !slices.ContainsFunc(after, func(app RunArchiveDeviceApp) bool { return app.Version == "" && app.Build == "" && app.SHA256 == "" }) {
		return ""
	}
	return appBuildVersions(before, after)
}

// appBuildVersions tells two sets of builds from the next two by all that was recorded
// of each, a device cloud's reference included.
func appBuildVersions(before, after []RunArchiveDeviceApp) string {
	builds := func(apps []RunArchiveDeviceApp) []string {
		out := []string{}
		for _, app := range apps {
			out = append(out, comparisonDigest([]string{app.AppID, app.Version, app.Build, app.SHA256, app.Ref}))
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	return changeVersions(builds(before), builds(after))
}

func joinNonEmpty(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), ", ")
}

func appNames(apps []RunArchiveDeviceApp) string {
	return namedApps(apps, func(app RunArchiveDeviceApp) string { return app.AppID })
}

// appFiles names the app files by as much of their digests as tells two apart.
func appFiles(apps []RunArchiveDeviceApp) string {
	return namedApps(apps, func(app RunArchiveDeviceApp) string {
		if app.SHA256 == "" {
			return ""
		}
		return "file " + shortScriptDigest(app.SHA256)
	})
}

func namedApps(apps []RunArchiveDeviceApp, name func(RunArchiveDeviceApp) string) string {
	var names []string
	for _, app := range apps {
		if text := name(app); text != "" {
			names = append(names, text)
		}
	}
	slices.Sort(names)
	return namedSome(slices.Compact(names))
}

// deviceKinds is which kind of device each session of a run drove. What a session
// first said of its device and what a device cloud said later are of one device: a
// known model stands for the time it was not, under each label it had.
type deviceKinds struct {
	sessions map[kindSession]*deviceKind
	tags     map[string]bool
	// units are the device and major system version each tagged label is of, and
	// unlogged the labels of which some session read no crash log.
	units    map[string]string
	unlogged map[string]bool
}

// kindSession names a session by its server's own ID, or where a record has none
// by its device's label.
type kindSession struct {
	group string
	vuser int
	of    string
}

// deviceKind is a session's device. Its cohort is "" when its model, platform or
// version is not known.
type deviceKind struct {
	cohort string
	labels []string
}

func newDeviceKinds(summaries []IntervalSummaryRecord) *deviceKinds {
	k := &deviceKinds{sessions: map[kindSession]*deviceKind{}, tags: map[string]bool{}, units: map[string]string{}, unlogged: map[string]bool{}}
	for _, summary := range summaries {
		if summary.Device == nil {
			continue
		}
		for _, session := range summary.Device.Sessions {
			k.add(session.Group, session.VUserID, deviceRecordFields(session.Record))
		}
	}
	return k
}

// add reads the session record a row or a summary carried, and returns the
// device's label, "" when it has none.
func (k *deviceKinds) add(group string, vuser int, evidence any) (named string) {
	record, ok := deviceprovider.RecordFromEvidence(evidence)
	if !ok {
		return ""
	}
	label := protocol.DeviceSummaryLabel(record.DeviceLabel)
	if strings.TrimSpace(record.DeviceLabel) != "" {
		named = label
	}
	if record.CrashLogSource == "" && record.CrashLogUnavailable != "" {
		k.unlogged[label] = true
	}
	key := kindSession{group, vuser, record.ProviderRef}
	if record.ProviderRef == "" {
		key.of = "label:" + label
	}
	kind := k.sessions[key]
	if kind == nil {
		if len(k.sessions) >= maxDeviceSessionAttempts {
			return named
		}
		kind = &deviceKind{}
		k.sessions[key] = kind
	}
	kind.cohort = firstNonEmpty(rca.DeviceCohort(record.Platform, record.PlatformVersion, record.Model), kind.cohort)
	if !slices.Contains(kind.labels, label) {
		kind.labels = append(kind.labels, label)
	}
	if record.DeviceTag != "" {
		k.tags[label] = true
		if major, _, _ := strings.Cut(record.PlatformVersion, "."); major != "" {
			k.units[label] = record.Platform + " " + major + " · " + record.DeviceTag
		}
	}
	return named
}

// crashesUnseen reports whether an app crash on a device may have gone unseen:
// no log of it was read, as on iOS, so only a failed step could show one.
func (k *deviceKinds) crashesUnseen(label string) bool {
	return iosDevice(label) || k != nil && k.unlogged[label]
}

// tagged reports whether a label holds what tells one device from another of its
// kind.
func (k *deviceKinds) tagged(label string) bool { return k.tags[label] }

// byLabel is what each device label is compared by. A label of sessions on
// several kinds of device is of none.
func (k *deviceKinds) byLabel() map[string]rca.DeviceKind {
	cohorts, groups := map[string]map[string]bool{}, map[string]map[string]bool{}
	for key, kind := range k.sessions {
		for _, label := range kind.labels {
			if groups[label] == nil {
				groups[label], cohorts[label] = map[string]bool{}, map[string]bool{}
			}
			groups[label][key.group] = true
			if kind.cohort != "" {
				cohorts[label][kind.cohort] = true
			}
		}
	}
	out := make(map[string]rca.DeviceKind, len(groups))
	for label, of := range groups {
		kind := rca.DeviceKind{Unit: k.units[label], Groups: strings.Join(slices.Sorted(maps.Keys(of)), "\n")}
		if len(cohorts[label]) == 1 {
			for cohort := range cohorts[label] {
				kind.Cohort = cohort
			}
		}
		out[label] = kind
	}
	return out
}

// cohorts names the kind of device each label stands for, or, where none is known,
// the one device it is, whichever minor version of its system it runs.
func (k *deviceKinds) cohorts() map[string]string {
	if k == nil {
		return nil
	}
	out := map[string]string{}
	for label, kind := range k.byLabel() {
		if name := firstNonEmpty(kind.Cohort, kind.Unit); name != "" {
			out[label] = name
		}
	}
	return out
}

// groupDevice is a kind of device a group drove: a cohort, or a device of no
// known one by its label and by the unit that label is of.
type groupDevice struct{ name, cohort, unit string }

// alike reports whether two are of one kind, which one device is, whatever minor
// version of its system it runs.
func (d groupDevice) alike(other groupDevice) bool {
	if d.cohort != "" && other.cohort != "" {
		return d.cohort == other.cohort
	}
	return d.name == other.name || d.unit != "" && d.unit == other.unit
}

// ofGroup lists the kinds of device a group drove, by name.
func (k *deviceKinds) ofGroup(group string) []groupDevice {
	var kinds []groupDevice
	for key, kind := range k.sessions {
		if key.group != group {
			continue
		}
		label := kind.labels[len(kind.labels)-1]
		device := groupDevice{name: firstNonEmpty(kind.cohort, label), cohort: kind.cohort, unit: k.units[label]}
		if !slices.Contains(kinds, device) {
			kinds = append(kinds, device)
		}
	}
	slices.SortFunc(kinds, func(a, b groupDevice) int {
		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.unit, b.unit))
	})
	return kinds
}

// deviceMixChanges is where a group ran on other kinds of device than in the
// baseline, which alone can make its steps slower or faster. Devices without a
// known kind may still be alike, so of them it is uncertain. groups are those
// of both runs.
func deviceMixChanges(current, baseline *deviceKinds, groups []string) []rca.RunChange {
	text := func(devices []groupDevice) string {
		if len(devices) == 0 {
			return rca.ChangeUnrecorded
		}
		var kinds []string
		for _, d := range devices {
			kinds = append(kinds, d.name)
		}
		kinds = slices.Compact(kinds)
		if more := len(kinds) - maxDeviceModelsNamed; more > 0 {
			return fmt.Sprintf("%s and %d more", strings.Join(kinds[:maxDeviceModelsNamed], ", "), more)
		}
		return strings.Join(kinds, ", ")
	}
	among := func(devices, others []groupDevice) bool {
		return !slices.ContainsFunc(devices, func(d groupDevice) bool { return !slices.ContainsFunc(others, d.alike) })
	}
	var out []rca.RunChange
	for _, group := range groups {
		before, after := baseline.ofGroup(group), current.ofGroup(group)
		if among(before, after) && among(after, before) {
			continue
		}
		unknown := slices.ContainsFunc(slices.Concat(before, after), func(d groupDevice) bool { return d.cohort == "" })
		c := rca.RunChange{Kind: rca.ChangeWorkload, Scope: group, Subject: rca.ChangeSubjectDevices, Before: text(before), After: text(after), Uncertain: unknown}
		if c.Before == c.After {
			c.Before, c.After = "", ""
		}
		out = append(out, c)
	}
	return out
}

// matchDeviceBaseline lets the run's devices be compared with those of their
// kind in the baseline, says so in the baseline's coverage, and names the ones
// that cannot be.
func matchDeviceBaseline(input *rca.AnalysisInput, ran, had *deviceKinds) []rca.Limitation {
	base := input.Detection.Baseline
	var matched, unmatched []string
	base.Series, matched, unmatched = rca.MatchDeviceCohorts(input.Detection.Series, ran.byLabel(), base.Series, had.byLabel())
	if i := slices.IndexFunc(input.Coverage, func(c rca.Coverage) bool { return c.Evidence == "baseline" }); i >= 0 && len(matched) > 0 {
		input.Coverage[i].Detail += fmt.Sprintf("; the launch or screen times of %d devices that it did not drive, or not for the same groups, were compared with its devices of the same model and major system version, and count as changed only beyond how far such devices usually lie apart, which is taken as 10%% at least: beside a single such device, a change below about %.0f%% is not seen", len(matched), 100*rca.DeviceApartSDs*rca.DeviceMinSpread*math.Sqrt2)
	}
	if len(unmatched) == 0 {
		return nil
	}
	return []rca.Limitation{{Code: rca.LimitationDeviceCohortUnmatched, Detail: fmt.Sprintf("the launch or screen times of %d devices were not compared with the baseline run: it measured none known to be of the same model and major system version, driven for the same groups, often enough (%s)", len(unmatched), namedSome(unmatched))}}
}
