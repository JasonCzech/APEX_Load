package api

import (
	"fmt"
	"maps"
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
// the app, the file, then the version and build. A device cloud's reference
// names one upload, so the same one is the same build, and another may be too.
func relateAppBuilds(a, b RunArchiveDeviceApp) appBuildRelation {
	switch {
	case a.AppID != "" && b.AppID != "" && a.AppID != b.AppID:
		return appBuildDiffers
	case a.SHA256 != "" && b.SHA256 != "":
		if a.SHA256 == b.SHA256 {
			return appBuildSame
		}
		return appBuildDiffers
	case differentAppBuild(a, b):
		return appBuildDiffers
	case a.Version != "" && a.Version == b.Version, a.Build != "" && a.Build == b.Build,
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
	var unknown []string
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
			changes = append(changes, rca.RunChange{Kind: rca.ChangeAppBuild, Scope: group, Before: openedAppText(old), After: openedAppText(now)})
			continue
		}
		for _, pair := range joinAppsByID(old, now) {
			c := rca.RunChange{Kind: rca.ChangeAppBuild, Scope: group, Subject: pair.id}
			relation := compareAppBuilds(pair.before, pair.after)
			switch {
			case len(pair.before) == 0:
				c.Before, c.After = noneRecorded, openedAppText(pair.after)
			case len(pair.after) == 0:
				c.Before, c.After = openedAppText(pair.before), noneRecorded
			case relation == appBuildSame:
				continue
			case relation == appBuildUnknown:
				unknown = append(unknown, group)
				c.Before, c.After = rca.ChangeUnrecorded, rca.ChangeUnrecorded
			default:
				c.Before, c.After = appBuildTexts(pair.before, pair.after)
			}
			c.Uncertain = c.Before != rca.ChangeUnrecorded && (incomplete || slices.ContainsFunc(slices.Concat(pair.before, pair.after), func(app RunArchiveDeviceApp) bool { return !app.reportedByDevice() }))
			changes = append(changes, c)
		}
	}
	var limitations []rca.Limitation
	if len(unknown) > 0 {
		limitations = append(limitations, rca.Limitation{Code: rca.LimitationAppBuildUnknown, Detail: "what app build the devices ran is not known for both the run and its baseline, so it is not known whether it changed (" + namedSome(slices.Compact(unknown)) + ")"})
	}
	if incomplete {
		limitations = append(limitations, rca.Limitation{Code: rca.LimitationDeviceAppsIncomplete, Detail: "the app builds the devices ran may not all be listed for the run or its baseline, so a build only one of them lists may have been in both"})
	}
	return changes, limitations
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
// has no id, all are.
func joinAppsByID(before, after []RunArchiveDeviceApp) []appPair {
	has := func(apps []RunArchiveDeviceApp, id string) bool {
		return slices.ContainsFunc(apps, func(app RunArchiveDeviceApp) bool { return app.AppID == id })
	}
	if has(before, "") || has(after, "") {
		return []appPair{{before: before, after: after}}
	}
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

// deviceKinds is which kind each device a run drove is, by label, and the
// labels each group drove. A device whose model, platform or version is not
// known has the kind "".
type deviceKinds struct {
	cohorts map[string]string
	groups  map[string]map[string]bool
}

func newDeviceKinds(summaries []IntervalSummaryRecord) *deviceKinds {
	k := &deviceKinds{cohorts: map[string]string{}, groups: map[string]map[string]bool{}}
	for _, summary := range summaries {
		if summary.Device == nil {
			continue
		}
		for _, session := range summary.Device.Sessions {
			k.add(session.Group, deviceRecordFields(session.Record))
		}
	}
	return k
}

// add reads the session record a row or a summary carried.
func (k *deviceKinds) add(group string, evidence any) {
	record, ok := deviceprovider.RecordFromEvidence(evidence)
	if !ok {
		return
	}
	label := protocol.DeviceSummaryLabel(record.DeviceLabel)
	if _, seen := k.cohorts[label]; !seen && len(k.cohorts) >= maxDeviceSessionAttempts {
		return
	}
	k.cohorts[label] = firstNonEmpty(rca.DeviceCohort(record.Platform, record.PlatformVersion, record.Model), k.cohorts[label])
	if k.groups[group] == nil {
		k.groups[group] = map[string]bool{}
	}
	k.groups[group][label] = true
}

// ofGroup lists the kinds of device a group drove, and those of no known kind by
// their label; known is false when there are any.
func (k *deviceKinds) ofGroup(group string) (kinds []string, known bool) {
	known = true
	for label := range k.groups[group] {
		known = known && k.cohorts[label] != ""
		kinds = append(kinds, firstNonEmpty(k.cohorts[label], label))
	}
	slices.Sort(kinds)
	return slices.Compact(kinds), known
}

// deviceMixChanges is where a group ran on other kinds of device than in the
// baseline, which alone can make its steps slower or faster. Devices without a
// known kind may still be alike, so of them it is uncertain. groups are those
// of both runs.
func deviceMixChanges(current, baseline *deviceKinds, groups []string) []rca.RunChange {
	text := func(kinds []string) string {
		if len(kinds) == 0 {
			return rca.ChangeUnrecorded
		}
		if more := len(kinds) - maxDeviceModelsNamed; more > 0 {
			return fmt.Sprintf("%s and %d more", strings.Join(kinds[:maxDeviceModelsNamed], ", "), more)
		}
		return strings.Join(kinds, ", ")
	}
	var out []rca.RunChange
	for _, group := range groups {
		before, knownBefore := baseline.ofGroup(group)
		after, knownAfter := current.ofGroup(group)
		if slices.Equal(before, after) {
			continue
		}
		c := rca.RunChange{Kind: rca.ChangeWorkload, Scope: group, Subject: "devices", Before: text(before), After: text(after), Uncertain: !knownBefore || !knownAfter}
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
	added, matched, unmatched := rca.MatchDeviceCohorts(input.Detection.Series, ran.cohorts, base.Series, had.cohorts)
	base.Series = append(base.Series, added...)
	if i := slices.IndexFunc(input.Coverage, func(c rca.Coverage) bool { return c.Evidence == "baseline" }); i >= 0 && len(matched) > 0 {
		input.Coverage[i].Detail += fmt.Sprintf("; the launch and screen times of %d devices it did not drive were compared with its devices of the same model and major system version", len(matched))
	}
	if len(unmatched) == 0 {
		return nil
	}
	return []rca.Limitation{{Code: rca.LimitationDeviceCohortUnmatched, Detail: fmt.Sprintf("the launch and screen times of %d devices were not compared with the baseline run, which drove none known to be of the same model and major system version (%s)", len(unmatched), namedSome(unmatched))}}
}
