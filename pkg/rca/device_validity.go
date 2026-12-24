package rca

import (
	"slices"
	"sort"
	"strings"
	"time"
)

// Device validity rules. All of them are about what the load was run with, the
// devices and the way to them, and not about the system under test.
const (
	// RuleDeviceSessionUnopened: device sessions never opened, so their VUsers'
	// load was never sent.
	RuleDeviceSessionUnopened = "device_session_unopened"
	// RuleDeviceLost: the server that drives a device stopped answering for it.
	RuleDeviceLost = "device_lost"
	// RuleDeviceSamplesMissing: too many of the devices' samples were not taken.
	// It makes a run suspect and lowers only what rests on those samples.
	RuleDeviceSamplesMissing = "device_samples_missing"
)

// LimitationDeviceSessionRowsExcluded: the rows of sessions that did not open
// are left out of the run's symptoms.
const LimitationDeviceSessionRowsExcluded = "device_session_rows_excluded"

// SeriesDeviceSessionFailures ends the ID of a hub's series of sessions it did
// not open, device_harness/<hub>/session_failures.
const SeriesDeviceSessionFailures = "session_failures"

// maxFindingDevices bounds the devices one finding names.
const maxFindingDevices = 5

// DeviceRule reports whether a validity rule is about a run's devices.
func DeviceRule(rule string) bool {
	return rule == RuleDeviceSessionUnopened || rule == RuleDeviceLost || rule == RuleDeviceSamplesMissing
}

// DeviceFault is a stretch in which a VUser had no device.
type DeviceFault struct {
	// Session names the VUser, and Device the device it had, "" when that is
	// not known. Host is the server that drives the device.
	Session, Device, Host string
	// Lifetime tells apart the VUsers that had one name after another, 0 when
	// that is not known.
	Lifetime uint64
	// Slot tells apart the devices one VUser was without at the same time.
	Slot       int
	Start, End time.Time
	// Returned says the device, or another in its place, answered at End.
	// Otherwise End is when the VUser last did anything.
	Returned bool
}

func (f DeviceFault) name() string {
	if f.Device != "" {
		return f.Device
	}
	return f.Session
}

// DeviceEvidence is what a run recorded of its VUsers' device sessions.
type DeviceEvidence struct {
	// Sessions is how many device sessions the run's VUsers were to open, and
	// Unopened how many never did.
	Sessions, Unopened int
	// Refused are when those failed to open, and Lost when the others were
	// without the device they had, each VUser's in time order.
	Refused, Lost []DeviceFault
	// Samples is how many sample rounds were kept, and MissingSamples how many
	// more were due.
	Samples, MissingSamples int64
}

// MissingShare is the part of the samples that were due and are missing.
func MissingShare(kept, missing int64) float64 {
	if kept < 0 || missing <= 0 {
		return 0
	}
	return float64(missing) / (float64(kept) + float64(missing))
}

// judge adds the devices' findings to the intervals they fell in, and returns
// what each rule makes of the run. Load need not be steady for a device to be
// missing, so every interval counts.
func (d *DeviceEvidence) judge(intervals []ValidityInterval, rules ValidityRules, findings [][]ValidityFinding) map[string]string {
	out := map[string]string{}
	if d == nil {
		return out
	}
	if d.Sessions > 0 && d.Unopened > 0 {
		share, threshold, verdict := float64(d.Unopened)/float64(d.Sessions), 0.0, ValiditySuspect
		if share >= rules.DeviceUnopenedInvalid {
			threshold, verdict = rules.DeviceUnopenedInvalid, ValidityInvalid
		}
		out[RuleDeviceSessionUnopened] = verdict
		during := make([][]DeviceFault, len(intervals))
		for _, f := range d.Refused {
			if first, _ := f.span(intervals); first >= 0 {
				during[first] = append(during[first], f)
			}
		}
		for i := range intervals {
			findings[i] = append(findings[i], byHost(during[i], ValidityFinding{Rule: RuleDeviceSessionUnopened, Value: share, Threshold: threshold, verdict: verdict})...)
		}
	}
	if len(d.Lost) > 0 {
		out[RuleDeviceLost] = ValiditySuspect
		during, gone := make([][]DeviceFault, len(intervals)), make([]int, len(intervals)+1)
		// A device lost twice within an interval is one device.
		type device struct {
			vuser    string
			lifetime uint64
			slot     int
		}
		counted := map[device]int{}
		for _, f := range d.Lost {
			first, last := f.span(intervals)
			if first < 0 {
				continue
			}
			for i := first; i <= last; i++ {
				during[i] = append(during[i], f)
			}
			if !f.Returned {
				last = len(intervals) - 1
			}
			of := device{f.Session, f.Lifetime, f.Slot}
			if first = max(first, counted[of]); first <= last {
				gone[first]++
				gone[last+1]--
				counted[of] = last + 1
			}
		}
		without, opened := 0, max(d.Sessions-d.Unopened, 1)
		for i := range intervals {
			without += gone[i]
			finding := ValidityFinding{Rule: RuleDeviceLost, Value: min(float64(without)/float64(opened), 1), verdict: ValiditySuspect}
			if len(during[i]) > 0 && without >= opened {
				finding.Threshold, finding.verdict = 1, ValidityInvalid
				out[RuleDeviceLost] = ValidityInvalid
			}
			findings[i] = append(findings[i], byHost(during[i], finding)...)
		}
	}
	if MissingShare(d.Samples, d.MissingSamples) > rules.DeviceSamplesMissing {
		out[RuleDeviceSamplesMissing] = ValiditySuspect
	}
	return out
}

// span is the first and last interval a fault fell in, or -1.
func (f DeviceFault) span(intervals []ValidityInterval) (first, last int) {
	first = sort.Search(len(intervals), func(i int) bool { return intervals[i].End.After(f.Start) })
	if first == len(intervals) || intervals[first].Start.After(f.End) {
		return -1, -1
	}
	last = first
	for last+1 < len(intervals) && intervals[last+1].Start.Before(f.End) {
		last++
	}
	return first, last
}

// byHost is a finding for each server that drives the devices of faults.
func byHost(faults []DeviceFault, finding ValidityFinding) []ValidityFinding {
	devices := map[string][]string{}
	for _, f := range faults {
		devices[f.Host] = append(devices[f.Host], f.name())
	}
	var out []ValidityFinding
	for host, names := range devices {
		of := finding
		names = uniqueSorted(names)
		of.Host, of.Devices = host, names[:min(len(names), maxFindingDevices)]
		out = append(out, of)
	}
	slices.SortFunc(out, func(a, b ValidityFinding) int { return strings.Compare(a.Host, b.Host) })
	return out
}
