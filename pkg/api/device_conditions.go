package api

import (
	"cmp"
	"fmt"
	"maps"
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
	// maxDeviceConditionNames bounds the devices one note names.
	maxDeviceConditionNames = 5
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

// deviceNoun is what a heat note calls the device.
func deviceNoun(model string) string {
	if strings.HasPrefix(strings.ToLower(model), "iphone") {
		return "iPhone"
	}
	return "iPad"
}

// deviceHeatText says that a device was hot; empty when it was not, or when it
// is a simulator, whose thermal state is not a device's.
func deviceHeatText(kind, model, start, end string) string {
	if deviceprovider.DeviceKind(kind) == deviceprovider.DeviceKindSimulator || !deviceHot(start) && !deviceHot(end) {
		return ""
	}
	return "the " + deviceNoun(model) + " was hot; it may have slowed itself down"
}

// deviceConditionNotes say, once for all devices it concerns, what the
// section's figures must not be read as.
func deviceConditionNotes(devices []DeviceExperienceDevice) []string {
	var simulators, unconfirmed []string
	hot := map[string][]string{}
	for _, device := range devices {
		switch deviceKindText(device.DeviceKind) {
		case deviceSimulatorText:
			simulators = append(simulators, device.Name)
		case deviceNotConfirmedText:
			unconfirmed = append(unconfirmed, device.Name)
		}
		if heat := deviceHeatText(device.DeviceKind, device.Model, device.ThermalStart, device.ThermalEnd); heat != "" {
			hot[heat] = append(hot[heat], device.Name+" ("+deviceThermalText(device.ThermalStart, device.ThermalEnd)+")")
		}
	}
	var notes []string
	if len(simulators) > 0 {
		notes = append(notes, deviceConditionNames(simulators)+": "+deviceSimulatorText+".")
	}
	if len(unconfirmed) > 0 {
		notes = append(notes, deviceConditionNames(unconfirmed)+": "+deviceNotConfirmedText+". It may have been a simulator.")
	}
	for _, heat := range slices.Sorted(maps.Keys(hot)) {
		notes = append(notes, deviceConditionNames(hot[heat])+": "+heat+".")
	}
	return notes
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

// deviceConditionDifferences lists how one iOS device's conditions differ
// between two runs, as far as both recorded them. A thermal state is listed
// apart: it changes from run to run.
func deviceConditionDifferences(current, baseline DeviceExperienceDevice) (setup, thermal []string) {
	if current.DeviceKind == "" || baseline.DeviceKind == "" {
		return nil, nil
	}
	differ := func(what, now, before string) []string {
		if now == "" || before == "" || now == before {
			return nil
		}
		return []string{fmt.Sprintf("%s %s in the current run, %s in the baseline", what, now, before)}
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
	setup = append(setup, differ("it was", kind(current), kind(baseline))...)
	// "iPad" alone, all that a simulator says, names no model.
	if strings.ContainsAny(current.Model, "0123456789") && strings.ContainsAny(baseline.Model, "0123456789") {
		setup = append(setup, differ("model", current.Model, baseline.Model)...)
	}
	version := func(device DeviceExperienceDevice) string {
		return strings.TrimSpace(strings.TrimPrefix(device.OS, "iOS"))
	}
	system := "iPadOS version"
	if deviceNoun(current.Model) != "iPad" {
		system = "iOS version"
	}
	if !sameVersionAsFarAsKnown(version(current), version(baseline)) {
		setup = append(setup, differ(system, version(current), version(baseline))...)
	}
	setup = append(setup, differ("window size", current.WindowSize, baseline.WindowSize)...)
	setup = append(setup, differ("orientation", current.Orientation, baseline.Orientation)...)
	if simulator := string(deviceprovider.DeviceKindSimulator); current.DeviceKind == simulator || baseline.DeviceKind == simulator {
		return setup, nil // a simulator's thermal state is not a device's
	}
	thermal = append(thermal, differ("thermal state at the start", current.ThermalStart, baseline.ThermalStart)...)
	thermal = append(thermal, differ("thermal state at the end", current.ThermalEnd, baseline.ThermalEnd)...)
	return setup, thermal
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
// cannot be laid to the app: another model, iPadOS version, window or
// orientation, a simulator against a real device, or an iPad that was hot in
// one run only. A smaller thermal difference is only noted
// (baselineDeviceNotes), or no two runs would compare.
func baselineDeviceConditionsQualification(current, baseline DeviceExperienceDevice) string {
	differences, thermal := deviceConditionDifferences(current, baseline)
	hot := func(device DeviceExperienceDevice) bool {
		return deviceHot(device.ThermalStart) || deviceHot(device.ThermalEnd)
	}
	if len(thermal) > 0 && hot(current) != hot(baseline) {
		differences = append(differences, thermal...)
	}
	if len(differences) == 0 {
		return ""
	}
	return baselineDeviceConditionsDiffer + ": " + strings.Join(differences, "; ")
}

// baselineDeviceNotes are each compared run's notes on its iOS devices, then
// how each device's conditions differ from a baseline's.
func baselineDeviceNotes(current *baselineComparisonRun, baselines []*baselineComparisonRun) []string {
	var notes []string
	for _, note := range current.deviceNotes {
		notes = append(notes, "Current run: "+note)
	}
	for _, baseline := range baselines {
		for _, note := range baseline.deviceNotes {
			notes = append(notes, baseline.identity.Name+": "+note)
		}
		for _, pair := range pairIOSDevices(current.devices, baseline.devices) {
			setup, thermal := deviceConditionDifferences(pair[0], pair[1])
			if differences := slices.Concat(setup, thermal); len(differences) > 0 {
				notes = append(notes, fmt.Sprintf("%s: %s: not in the same conditions in both runs: %s.", baseline.identity.Name, pair[0].Name, strings.Join(differences, "; ")))
			}
		}
	}
	return notes
}

// pairIOSDevices pairs two runs' iOS devices by their tag, and the rest by
// group and VUser: a device label holds the iPadOS version, and in older
// archives the model, so the rows of a device that changed one do not pair.
func pairIOSDevices(current, baseline []baselineDeviceEntry) [][2]DeviceExperienceDevice {
	// Only the whole-run entries: one per device.
	devices := func(entries []baselineDeviceEntry) []baselineDeviceEntry {
		return slices.DeleteFunc(slices.Clone(entries), func(entry baselineDeviceEntry) bool {
			return entry.step != "" || entry.device.DeviceKind == ""
		})
	}
	now, before := devices(current), devices(baseline)
	used := make([]bool, len(before))
	pairs := make([][2]DeviceExperienceDevice, 0, len(now))
	pair := func(same func(a, b baselineDeviceEntry) bool) {
		now = slices.DeleteFunc(now, func(entry baselineDeviceEntry) bool {
			for i, other := range before {
				if !used[i] && same(entry, other) {
					used[i] = true
					pairs = append(pairs, [2]DeviceExperienceDevice{entry.device, other.device})
					return true
				}
			}
			return false
		})
	}
	pair(func(a, b baselineDeviceEntry) bool {
		return a.device.DeviceTag != "" && a.device.DeviceTag == b.device.DeviceTag
	})
	pair(func(a, b baselineDeviceEntry) bool { return a.group == b.group && a.vuser == b.vuser })
	return pairs
}
