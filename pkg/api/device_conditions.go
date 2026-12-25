package api

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// What an iOS session ran on and in which state, in words. The dashboard's
// deviceConditions.ts says the same. A session that did not record it (Android,
// a device cloud, an older generator) has no words here.

const (
	deviceSimulatorText    = "simulator, not iPad performance"
	deviceNotConfirmedText = "device not confirmed"
	// maxDeviceConditionNames bounds the devices one note names, and
	// maxDeviceConditionNotes the notes on how one baseline's devices differ.
	maxDeviceConditionNames = 5
	maxDeviceConditionNotes = 5
)

// deviceKindText is the label of a session that is not known to have run on a
// real device; empty for one that is, or that nobody asked.
func deviceKindText(kind string) string {
	switch deviceprovider.DeviceKind(kind) {
	case deviceprovider.DeviceKindSimulator:
		return deviceSimulatorText
	case deviceprovider.DeviceKindUnconfirmed:
		return deviceNotConfirmedText
	}
	return ""
}

// deviceWindowText is a session's window and how it was held ("820x1180
// portrait"), as far as they are known.
func deviceWindowText(size, orientation string) string {
	return strings.TrimSpace(size + " " + orientation)
}

// deviceHot reports a thermal state in which iOS slows a device down.
func deviceHot(state string) bool { return state == "serious" || state == "critical" }

// deviceThermalText states both readings, a missing one as not known.
func deviceThermalText(start, end string) string {
	return fmt.Sprintf("%s at the start, %s at the end", cmp.Or(start, "not known"), cmp.Or(end, "not known"))
}

// deviceThermalUnknownText says which of an iOS session's two temperature
// readings are missing, so that a device never read does not look like a cool
// one. Empty for a simulator, whose thermal state is not a device's, and for a
// session that did not record what it ran on (Android, a device cloud, an older
// generator).
func deviceThermalUnknownText(kind, start, end string) string {
	switch deviceprovider.DeviceKind(kind) {
	case deviceprovider.DeviceKindReal, deviceprovider.DeviceKindUnconfirmed:
	default:
		return ""
	}
	switch {
	case start == "" && end == "":
		return "temperature not known at the start or the end"
	case start == "":
		return "temperature not known at the start"
	case end == "":
		return "temperature not known at the end"
	}
	return ""
}

// deviceThermalCSV is a thermal state as the CSV writes it: "not known" for a
// reading that should be there and is not; empty, which writes no row, where no
// reading is expected.
func deviceThermalCSV(kind, state string) string {
	if state == "" && deviceThermalUnknownText(kind, "", "") != "" {
		return "not known"
	}
	return state
}

// isIPad reports a model that is an iPad: "iPad15,3", or "iPad" alone.
func isIPad(model string) bool { return strings.HasPrefix(strings.ToLower(model), "ipad") }

// deviceTitle is a device's name as a title: "iPad" is put before the name of
// an iPad whose label does not say it ("iOS 27.3 · 3fa9c1"). The label itself,
// which SLA filters and comparisons key on, is not changed.
func deviceTitle(name, model string) string {
	if !isIPad(model) || strings.Contains(strings.ToLower(name), "ipad") {
		return name
	}
	return "iPad · " + name
}

// deviceNoun is what a note calls the device: only a known model is an iPad
// or an iPhone.
func deviceNoun(model string) string {
	switch {
	case isIPad(model):
		return "iPad"
	case strings.HasPrefix(strings.ToLower(model), "iphone"):
		return "iPhone"
	}
	return "device"
}

// deviceSystemName is what an iOS session's system is called: iPadOS only on
// a model that is an iPad.
func deviceSystemName(model string) string {
	if isIPad(model) {
		return "iPadOS"
	}
	return "iOS"
}

func deviceHotText(noun string) string {
	return "the " + noun + " was hot; it may have slowed itself down"
}

// deviceWasHot reports a hot device; never a simulator, whose thermal state is
// not a device's.
func deviceWasHot(device DeviceExperienceDevice) bool {
	return deviceprovider.DeviceKind(device.DeviceKind) != deviceprovider.DeviceKindSimulator && (deviceHot(device.ThermalStart) || deviceHot(device.ThermalEnd))
}

// Findings about what a run's device figures must not be read as. The
// evidence is there, so none of them is missing evidence, costs a completeness
// score or changes a verdict's status.
const (
	completenessDimensionDeviceSimulator    = "device_simulator"
	completenessDimensionDeviceNotConfirmed = "device_not_confirmed"
	completenessDimensionDeviceHot          = "device_hot"
	completenessDimensionDeviceHeatUnknown  = "device_temperature_unknown"
)

// deviceFindingTitles are the titles of the completeness findings that are
// about the devices' figures and not about missing evidence.
var deviceFindingTitles = map[string]string{
	completenessDimensionDeviceTiming:       deviceTimingFindingTitle,
	completenessDimensionDeviceSimulator:    "Device results are from a simulator",
	completenessDimensionDeviceNotConfirmed: "Device not confirmed to be a real one",
	completenessDimensionDeviceHot:          "Device was hot during the run",
	completenessDimensionDeviceHeatUnknown:  "Device temperature not known",
}

// deviceConditionsTitle is the title of the one report finding that stands for
// several findings on the devices' conditions.
const deviceConditionsTitle = "Device conditions limit the results"

// isDeviceCondition reports a finding of deviceConditionFindings.
func isDeviceCondition(finding RunArchiveCompletenessFinding) bool {
	return finding.Dimension != completenessDimensionDeviceTiming && deviceFindingTitles[finding.Dimension] != ""
}

// deviceConditionFindings say, once for all devices it concerns, what a run's
// device figures must not be read as. The statement comes before the names, so
// a format that cuts a long line cuts names only.
func deviceConditionFindings(devices []DeviceExperienceDevice) []RunArchiveCompletenessFinding {
	var simulators, unconfirmed, hot, unread []string
	hotNoun := ""
	for _, device := range devices {
		switch deviceKindText(device.DeviceKind) {
		case deviceSimulatorText:
			simulators = append(simulators, device.Name)
		case deviceNotConfirmedText:
			unconfirmed = append(unconfirmed, device.Name)
		}
		if missing := deviceThermalUnknownText(device.DeviceKind, device.ThermalStart, device.ThermalEnd); missing != "" && !deviceWasHot(device) {
			unread = append(unread, device.Name+" ("+missing+")")
		}
		if deviceWasHot(device) {
			hot = append(hot, device.Name+" ("+deviceThermalText(device.ThermalStart, device.ThermalEnd)+")")
			if noun := deviceNoun(device.Model); hotNoun == "" || hotNoun == noun {
				hotNoun = noun
			} else {
				hotNoun = "device"
			}
		}
	}
	var findings []RunArchiveCompletenessFinding
	add := func(dimension, statement string, names []string) {
		if len(names) > 0 {
			findings = append(findings, RunArchiveCompletenessFinding{Dimension: dimension, Severity: "warning", Message: capitalizeFirst(statement) + ": " + deviceConditionNames(names) + "."})
		}
	}
	add(completenessDimensionDeviceSimulator, deviceSimulatorText, simulators)
	add(completenessDimensionDeviceNotConfirmed, deviceNotConfirmedText+"; it may have been a simulator", unconfirmed)
	add(completenessDimensionDeviceHot, deviceHotText(hotNoun), hot)
	add(completenessDimensionDeviceHeatUnknown, "device temperature not known, so heat cannot be ruled out", unread)
	return findings
}

// deviceConditionNotes are the texts of deviceConditionFindings.
func deviceConditionNotes(devices []DeviceExperienceDevice) []string {
	var notes []string
	for _, finding := range deviceConditionFindings(devices) {
		notes = append(notes, finding.Message)
	}
	return notes
}

// reportDeviceConditions are the texts of a report's findings on the devices'
// conditions.
func reportDeviceConditions(report *RunArchiveReport) []string {
	var notes []string
	for _, finding := range report.Completeness.Findings {
		if isDeviceCondition(finding) {
			notes = append(notes, finding.Message)
		}
	}
	return notes
}

// runContextDeviceConditions are the texts that a report's run context shows:
// none that the note in its verdict section already states.
func runContextDeviceConditions(d *runArchiveHTMLReportData) []string {
	notes := reportDeviceConditions(d.Report)
	if d.keepDeviceConditions || !slices.ContainsFunc(d.Profile.IncludedSections, func(id string) bool { return id == "verdict" || id == "official_outcome" }) {
		return notes
	}
	return slices.DeleteFunc(notes, func(note string) bool { return strings.Contains(d.Verdict.Note, note) })
}

func deviceConditionNames(names []string) string {
	text := strings.Join(names[:min(len(names), maxDeviceConditionNames)], "; ")
	if more := len(names) - maxDeviceConditionNames; more > 0 {
		text += fmt.Sprintf("; and %d more", more)
	}
	return text
}

// baselineDeviceConditionsDiffer starts the qualification of a row whose iPad
// was not in comparable conditions in the two runs.
const baselineDeviceConditionsDiffer = "Device conditions differ"

// baselineDeviceConditionsUnknown starts the qualification of a row whose iPad
// cannot be compared, because a run's device rows could not be read.
const baselineDeviceConditionsUnknown = "Device conditions could not be compared"

// ownIOSDevice reports a device of an iOS session on the script's own Appium
// server, also in an archive that did not record what kind it was. A device
// cloud's is not one.
func ownIOSDevice(device DeviceExperienceDevice) bool {
	return device.DeviceKind != "" || strings.HasPrefix(device.OS, "iOS") && !deviceprovider.IsCloud(device.Provider)
}

// deviceConditionDifferences lists how one iOS device's conditions differ
// between two runs, as far as they are known. The limiting ones can by
// themselves explain another time: another model, iPadOS version, window or
// orientation, a simulator against a real device, or a device that was hot in
// one run only, whatever is known of the other. The minor ones are the smaller
// thermal differences, which nearly every two runs have.
func deviceConditionDifferences(current, baseline DeviceExperienceDevice) (limiting, minor []string) {
	if !ownIOSDevice(current) || !ownIOSDevice(baseline) {
		return nil, nil
	}
	inBoth := func(what, now, before string) string {
		return fmt.Sprintf("%s %s in the current run, %s in the baseline", what, now, before)
	}
	differ := func(what, now, before string) []string {
		if now == "" || before == "" || now == before {
			return nil
		}
		return []string{inBoth(what, now, before)}
	}
	kind := func(device DeviceExperienceDevice) string {
		switch deviceprovider.DeviceKind(device.DeviceKind) {
		case deviceprovider.DeviceKindReal:
			return "a real device"
		case deviceprovider.DeviceKindSimulator:
			return "a simulator"
		}
		return ""
	}
	limiting = append(limiting, differ("it was", kind(current), kind(baseline))...)
	if deviceModelKnown(current) && deviceModelKnown(baseline) {
		limiting = append(limiting, differ("model", current.Model, baseline.Model)...)
	}
	version := func(device DeviceExperienceDevice) string {
		return strings.TrimSpace(strings.TrimPrefix(device.OS, "iOS"))
	}
	if !sameVersionAsFarAsKnown(version(current), version(baseline)) {
		limiting = append(limiting, differ(deviceSystemName(cmp.Or(current.Model, baseline.Model))+" version", version(current), version(baseline))...)
	}
	limiting = append(limiting, differ("window size", current.WindowSize, baseline.WindowSize)...)
	limiting = append(limiting, differ("orientation", current.Orientation, baseline.Orientation)...)
	// Recording may slow a device: a difference is noted, not held.
	minor = append(minor, differ("screen recording", current.VideoRecording, baseline.VideoRecording)...)
	if simulator := string(deviceprovider.DeviceKindSimulator); current.DeviceKind == simulator || baseline.DeviceKind == simulator {
		return limiting, minor // a simulator's thermal state is not a device's
	}
	if now, before := deviceWasHot(current), deviceWasHot(baseline); now != before {
		hot, where := current, "current run"
		if before {
			hot, where = baseline, "baseline"
		}
		reading := func(state string) string { return cmp.Or(state, "not known") }
		return append(limiting, fmt.Sprintf("the %s was hot in the %s only", deviceNoun(cmp.Or(hot.Model, current.Model, baseline.Model)), where),
			inBoth("thermal state at the start", reading(current.ThermalStart), reading(baseline.ThermalStart)),
			inBoth("thermal state at the end", reading(current.ThermalEnd), reading(baseline.ThermalEnd))), minor
	}
	minor = append(minor, differ("thermal state at the start", current.ThermalStart, baseline.ThermalStart)...)
	minor = append(minor, differ("thermal state at the end", current.ThermalEnd, baseline.ThermalEnd)...)
	return limiting, minor
}

// deviceModelKnown reports a hardware model ("iPad15,3"): "iPad" alone, all
// that a simulator says, is none.
func deviceModelKnown(device DeviceExperienceDevice) bool {
	return strings.ContainsAny(device.Model, "0123456789")
}

// sameVersionAsFarAsKnown compares the parts both versions have: a session
// that iPadOS did not answer has the version of its capabilities, which
// Appium cuts to two parts ("27.3" for 27.3.1).
func sameVersionAsFarAsKnown(a, b string) bool {
	left, right := strings.Split(a, "."), strings.Split(b, ".")
	known := min(len(left), len(right))
	return slices.Equal(left[:known], right[:known])
}

// baselineDeviceConditionsQualification limits a pair of rows whose times
// cannot be laid to the app. A minor difference is only noted
// (baselineDeviceNotes), or no two runs would compare.
func baselineDeviceConditionsQualification(current, baseline DeviceExperienceDevice) string {
	limiting, _ := deviceConditionDifferences(current, baseline)
	if len(limiting) == 0 {
		return ""
	}
	return baselineDeviceConditionsDiffer + ": " + strings.Join(limiting, "; ")
}

// baselineGroupConditions are the qualifications of the transaction rows of
// each group whose iPads were not the same, or not in comparable conditions, in
// the two runs: the group's transactions hold its steps. When a run's device
// rows could not be read, no group that had an iPad can be compared.
func baselineGroupConditions(current, baseline *baselineComparisonRun) map[string]string {
	out := map[string]string{}
	unread := ""
	if why := baseline.identity.DevicesUnavailable; why != "" {
		unread = "the baseline's " + why
	}
	if why := current.identity.DevicesUnavailable; why != "" {
		unread = "the current run's " + why
	}
	if unread != "" {
		for _, run := range []*baselineComparisonRun{current, baseline} {
			for group := range run.iosGroups {
				out[group] = baselineDeviceConditionsUnknown + ": " + unread
			}
			for _, entry := range iosDevices(run.devices) {
				out[entry.group] = baselineDeviceConditionsUnknown + ": " + unread
			}
		}
		return out
	}
	for _, group := range iosDevicesByGroup(current.devices, baseline.devices) {
		var texts []string
		for _, pair := range group.pairs {
			if limiting := pair.limiting(); len(limiting) > 0 {
				texts = append(texts, pair.current.device.Name+": "+strings.Join(limiting, "; "))
			}
		}
		for _, only := range group.inOneRunOnly() {
			if len(only.limiting) > 0 {
				texts = append(texts, only.name+": "+strings.Join(only.limiting, "; "))
			}
		}
		if len(texts) == 0 {
			continue
		}
		out[group.name] = baselineDeviceConditionsDiffer + ": " + texts[0]
		if more := int64(len(texts) - 1); more > 0 {
			out[group.name] += "; and " + reportCountNoun(more, "more device", "more devices") + " of the group"
		}
	}
	return out
}

// noteIOSGroup notes a group of which a row's session record names an iOS
// device whose conditions a comparison looks at (ownIOSDevice).
func (r *baselineComparisonRun) noteIOSGroup(tx *TransactionEvent, group string) {
	raw, present := tx.ProtocolEvidence[deviceprovider.EvidenceKey]
	if !present || r.iosGroups[group] {
		return
	}
	record, ok := deviceprovider.RecordFromEvidence(raw)
	if !ok || !ownIOSDevice(DeviceExperienceDevice{DeviceKind: string(record.DeviceKind), OS: record.Platform, Provider: record.Provider}) {
		return
	}
	if r.iosGroups == nil {
		r.iosGroups = map[string]bool{}
	}
	r.iosGroups[group] = true
}

// baselineDeviceNotes are each compared run's notes on its iOS devices, then
// how the devices' conditions differ from a baseline's: one note for all
// devices with the same differences, the limiting ones first. A group that had
// other iPads is named when its devices' own notes do not say so: the iPad may
// have moved to another group.
func baselineDeviceNotes(current *baselineComparisonRun, baselines []*baselineComparisonRun) []string {
	var notes []string
	for _, note := range current.deviceNotes {
		notes = append(notes, "Current run: "+note)
	}
	for _, baseline := range baselines {
		for _, note := range baseline.deviceNotes {
			notes = append(notes, baseline.identity.Name+": "+note)
		}
		var first, last []string
		names := map[string][]string{}
		add := func(statement, differences, name string, isFirst bool) {
			if differences != "" {
				statement += " (" + differences + ")"
			}
			if len(names[statement]) == 0 {
				if isFirst {
					first = append(first, statement)
				} else {
					last = append(last, statement)
				}
			}
			names[statement] = append(names[statement], name)
		}
		type sessions struct{ current, baseline string }
		replaced := map[sessions]bool{}
		for _, pair := range pairIOSDevices(current.devices, baseline.devices) {
			limiting, minor := deviceConditionDifferences(pair.current.device, pair.baseline.device)
			differences := strings.Join(slices.Concat(limiting, minor), "; ")
			if pair.another {
				replaced[sessions{pair.current.device.SessionKey, pair.baseline.device.SessionKey}] = true
				add(pair.baselineNoun()+" in the baseline", differences, pair.replacement(), true)
			} else if differences != "" {
				add("not in the same conditions in both runs", differences, pair.current.device.Name, len(limiting) > 0)
			}
		}
		for _, group := range iosDevicesByGroup(current.devices, baseline.devices) {
			for _, pair := range group.pairs {
				if pair.another && !replaced[sessions{pair.current.device.SessionKey, pair.baseline.device.SessionKey}] {
					limiting, minor := deviceConditionDifferences(pair.current.device, pair.baseline.device)
					add("group "+group.name+" ran on "+pair.baselineNoun()+" in the baseline", strings.Join(slices.Concat(limiting, minor), "; "), pair.replacement(), true)
				}
			}
			for _, only := range group.inOneRunOnly() {
				add("group "+group.name+" did not have the same devices in both runs", "", only.name, true)
			}
		}
		more := 0
		for i, statement := range slices.Concat(first, last) {
			if i >= maxDeviceConditionNotes {
				more += len(names[statement])
				continue
			}
			notes = append(notes, fmt.Sprintf("%s: %s: %s.", baseline.identity.Name, statement, deviceConditionNames(names[statement])))
		}
		if more > 0 {
			notes = append(notes, fmt.Sprintf("%s: other conditions differ on %s.", baseline.identity.Name, reportCountNoun(int64(more), "more device", "more devices")))
		}
	}
	return notes
}

// iosDevicePair is a device of the current run and what a baseline has in its
// place; another says that the two are known to be different devices.
type iosDevicePair struct {
	current, baseline baselineDeviceEntry
	another           bool
}

// limiting are the differences that keep a group's times from being judged:
// the devices' own, and another device of which nothing shows that it is the
// same model. A simulator never says a model, and may be made anew for a run.
func (p iosDevicePair) limiting() []string {
	now, before := p.current.device, p.baseline.device
	limiting, _ := deviceConditionDifferences(now, before)
	simulator := string(deviceprovider.DeviceKindSimulator)
	if p.another && !(deviceModelKnown(now) && deviceModelKnown(before)) && !(now.DeviceKind == simulator && before.DeviceKind == simulator) {
		limiting = append(limiting, "another device, and its model is not known in both runs")
	}
	return limiting
}

// baselineNoun is what a note calls the baseline's device of a replaced one:
// "another iPad", or "an iPhone" where the current run had an iPad.
func (p iosDevicePair) baselineNoun() string {
	now, before := deviceNoun(p.current.device.Model), deviceNoun(p.baseline.device.Model)
	switch {
	case now == before:
		return "another " + before
	case now == "device" || before == "device":
		return "another device"
	}
	return "an " + before
}

func (p iosDevicePair) replacement() string {
	return p.current.device.Name + " instead of " + p.baseline.device.Name
}

// iosDevices are a run's iOS devices: only the whole-run entries, one per
// device.
func iosDevices(entries []baselineDeviceEntry) []baselineDeviceEntry {
	return slices.DeleteFunc(slices.Clone(entries), func(entry baselineDeviceEntry) bool {
		return entry.step != "" || !ownIOSDevice(entry.device)
	})
}

// iosGroupDevices are the iOS devices of one group that had some in both runs:
// all of them, how they pair within the group, and those without a partner.
type iosGroupDevices struct {
	name                      string
	current, baseline         []baselineDeviceEntry
	pairs                     []iosDevicePair
	currentOnly, baselineOnly []baselineDeviceEntry
}

// iosDevicesByGroup pairs two runs' iOS devices within each group. The group's
// times come from the devices it had, wherever else those ran in the other run.
func iosDevicesByGroup(current, baseline []baselineDeviceEntry) []iosGroupDevices {
	now, before := iosDevices(current), iosDevices(baseline)
	of := func(entries []baselineDeviceEntry, group string) []baselineDeviceEntry {
		return slices.DeleteFunc(slices.Clone(entries), func(entry baselineDeviceEntry) bool { return entry.group != group })
	}
	var groups []iosGroupDevices
	seen := map[string]bool{}
	for _, entry := range now {
		if seen[entry.group] {
			continue
		}
		seen[entry.group] = true
		group := iosGroupDevices{name: entry.group, current: of(now, entry.group), baseline: of(before, entry.group)}
		if len(group.baseline) == 0 {
			continue
		}
		group.pairs, group.currentOnly, group.baselineOnly = matchIOSDevices(group.current, group.baseline)
		group.pairReplaced()
		groups = append(groups, group)
	}
	return groups
}

// pairReplaced pairs the devices left over with one that is like it: one device
// was replaced, and the list's order changed, so their VUsers differ. A device
// that the group had in both runs is not a replacement.
func (g *iosGroupDevices) pairReplaced() {
	inOneRun := func(entry baselineDeviceEntry, others []baselineDeviceEntry) bool {
		return entry.device.DeviceTag != "" && !slices.ContainsFunc(others, func(other baselineDeviceEntry) bool { return other.device.DeviceTag == entry.device.DeviceTag })
	}
	g.currentOnly = slices.DeleteFunc(g.currentOnly, func(entry baselineDeviceEntry) bool {
		if !inOneRun(entry, g.baseline) {
			return false
		}
		for i, other := range g.baselineOnly {
			pair := iosDevicePair{current: entry, baseline: other, another: true}
			if inOneRun(other, g.current) && len(pair.limiting()) == 0 {
				g.pairs = append(g.pairs, pair)
				g.baselineOnly = slices.Delete(g.baselineOnly, i, i+1)
				return true
			}
		}
		return false
	})
}

// iosDeviceInOneRun is a device that its group had in one run only, and what
// keeps the group's times from being judged for it.
type iosDeviceInOneRun struct {
	name     string
	limiting []string
}

// inOneRunOnly are the devices that the group had in one run only. They limit
// its times unless they are like every device it had in the other run. With an
// untagged device left over nothing is known: it may be the one missing.
func (g iosGroupDevices) inOneRunOnly() []iosDeviceInOneRun {
	if slices.ContainsFunc(slices.Concat(g.currentOnly, g.baselineOnly), func(entry baselineDeviceEntry) bool { return entry.device.DeviceTag == "" }) {
		return nil
	}
	var out []iosDeviceInOneRun
	find := func(left, others []baselineDeviceEntry, where string, pair func(entry, other baselineDeviceEntry) iosDevicePair) {
		for _, entry := range left {
			if slices.ContainsFunc(others, func(other baselineDeviceEntry) bool { return other.device.DeviceTag == entry.device.DeviceTag }) {
				continue // two VUsers shared the device
			}
			only := iosDeviceInOneRun{name: entry.device.Name + " in the " + where + " only"}
			for _, other := range others {
				if only.limiting = pair(entry, other).limiting(); len(only.limiting) > 0 {
					break
				}
			}
			out = append(out, only)
		}
	}
	find(g.currentOnly, g.baseline, "current run", func(entry, other baselineDeviceEntry) iosDevicePair {
		return iosDevicePair{current: entry, baseline: other, another: true}
	})
	find(g.baselineOnly, g.current, "baseline", func(entry, other baselineDeviceEntry) iosDevicePair {
		return iosDevicePair{current: other, baseline: entry, another: true}
	})
	return out
}

// pairIOSDevices pairs two runs' iOS devices, whichever group had them.
func pairIOSDevices(current, baseline []baselineDeviceEntry) []iosDevicePair {
	pairs, _, _ := matchIOSDevices(iosDevices(current), iosDevices(baseline))
	return pairs
}

// matchIOSDevices pairs iOS devices by their tag, first where the same VUser
// had them, and the rest by group and VUser; left are those without a partner.
// The tag stays when the device's label changes with its iPadOS version. An
// archive that did not record the device's kind pairs by the tag only.
func matchIOSDevices(current, baseline []baselineDeviceEntry) (pairs []iosDevicePair, currentLeft, baselineLeft []baselineDeviceEntry) {
	now, before := slices.Clone(current), baseline
	used := make([]bool, len(before))
	pair := func(same func(a, b baselineDeviceEntry) bool) {
		now = slices.DeleteFunc(now, func(entry baselineDeviceEntry) bool {
			for i, other := range before {
				if !used[i] && same(entry, other) {
					used[i] = true
					tag, otherTag := entry.device.DeviceTag, other.device.DeviceTag
					pairs = append(pairs, iosDevicePair{current: entry, baseline: other, another: tag != "" && otherTag != "" && tag != otherTag})
					return true
				}
			}
			return false
		})
	}
	sameTag := func(a, b baselineDeviceEntry) bool {
		return a.device.DeviceTag != "" && a.device.DeviceTag == b.device.DeviceTag
	}
	sameUser := func(a, b baselineDeviceEntry) bool { return a.group == b.group && a.vuser == b.vuser }
	pair(func(a, b baselineDeviceEntry) bool { return sameTag(a, b) && sameUser(a, b) })
	pair(sameTag)
	pair(func(a, b baselineDeviceEntry) bool {
		return sameUser(a, b) && a.device.DeviceKind != "" && b.device.DeviceKind != ""
	})
	for i, entry := range before {
		if !used[i] {
			baselineLeft = append(baselineLeft, entry)
		}
	}
	return pairs, now, baselineLeft
}

// baselineDevicesByTag are each run's device entries with an iOS device under
// one label in all runs: a new iPadOS version changes its label, but not its
// tag. The label is the current run's, or the first baseline's that has the
// device. A tag that a run has under two labels, and a label that has two
// tags, stay as they are.
func baselineDevicesByTag(runs []*baselineComparisonRun) [][]baselineDeviceEntry {
	names := map[string]string{}
	out := make([][]baselineDeviceEntry, len(runs))
	for i, run := range runs {
		labels, tags := map[string]map[string]bool{}, map[string]map[string]bool{}
		note := func(set map[string]map[string]bool, key, value string) {
			if set[key] == nil {
				set[key] = map[string]bool{}
			}
			set[key][value] = true
		}
		for _, entry := range run.devices {
			tag := ""
			if ownIOSDevice(entry.device) {
				tag = entry.device.DeviceTag
			}
			note(tags, entry.label, tag)
			if tag != "" && entry.label != "" {
				note(labels, tag, entry.label)
			}
		}
		renamed := map[string]string{}
		for tag, found := range labels {
			for label := range found {
				if len(found) > 1 || len(tags[label]) > 1 {
					continue
				}
				if name, seen := names[tag]; !seen {
					names[tag] = label
				} else if len(tags[name]) == 0 {
					renamed[label] = name
				}
			}
		}
		out[i] = slices.Clone(run.devices)
		for j := range out[i] {
			if name := renamed[out[i][j].label]; name != "" {
				out[i][j].label = name
			}
		}
	}
	return out
}
