package rca

import (
	"math"
	"slices"
	"strings"
)

// Limitations of comparing a run's devices and their app with a baseline's.
const (
	// LimitationAppBuildUnknown: what app build the devices ran is not known
	// for both runs.
	LimitationAppBuildUnknown = "app_build_unknown"
	// LimitationDeviceAppsIncomplete: a run's list of app builds may miss one.
	LimitationDeviceAppsIncomplete = "device_apps_incomplete"
	// LimitationDeviceCohortUnmatched: the baseline measured no device like one
	// of the run's, doing the same.
	LimitationDeviceCohortUnmatched = "device_cohort_unmatched"
)

// DeviceCohort is what devices are compared by: the model and the major version
// of the operating system. It is "" when any of them is not known, for nothing
// then says that two devices are alike.
func DeviceCohort(platform, version, model string) string {
	major, _, _ := strings.Cut(strings.TrimSpace(version), ".")
	platform, model = strings.TrimSpace(platform), strings.TrimSpace(model)
	if platform == "" || major == "" || model == "" {
		return ""
	}
	return model + " · " + platform + " " + major
}

// How far apart devices of a kind are taken to be: at least DeviceMinSpread of
// their usual value, as one standard deviation, for few devices show little of
// it; and a device's value counts beyond DeviceApartSDs of them.
const (
	DeviceMinSpread = 0.1
	DeviceApartSDs  = 3.0
)

// DeviceKind is what makes a run's device comparable with a baseline's: its
// cohort, "" when it is not known, the groups that drove it, whose scripts say
// which screens it showed, and in Unit the one device it is, at a major version
// of its system, "" when that is not known.
type DeviceKind struct{ Cohort, Groups, Unit string }

// alike is what other devices share with it.
func (k DeviceKind) alike() DeviceKind { return DeviceKind{Cohort: k.Cohort, Groups: k.Groups} }

// MatchDeviceCohorts readies a baseline's series to be compared with those of a
// run's devices, by metric. A device that both runs drove for the same groups is
// compared with itself, also when a minor update of its system changed its label.
// Any other is compared with the baseline's devices of its
// kind, and never with a device of its name that did something else. ran and had
// are the kinds of the runs' devices by label. It returns the baseline's series
// to compare with, the labels a series was added for, and those of the devices a
// symptom of which is compared with nothing.
func MatchDeviceCohorts(run []Series, ran map[string]DeviceKind, base []Series, had map[string]DeviceKind) (out []Series, matched, unmatched []string) {
	type measured struct {
		of     DeviceKind
		metric string
	}
	// One tag stands for two emulators of the same serial: where the kind of both is
	// known, it says so.
	type one struct {
		cohort string
		series Series
	}
	pools, units := map[measured][]Series{}, map[measured]one{}
	own := map[string]bool{}
	for _, s := range base {
		label, m, ok := deviceMetricOf(s.ID)
		if !ok || m.Harness || s.role() != RoleSymptom {
			out = append(out, s)
			continue
		}
		now, known := ran[label]
		then, listed := had[label]
		if !known || !listed || now.Groups == then.Groups {
			own[s.ID] = true
			out = append(out, s)
		}
		if then.Cohort != "" {
			of := measured{then.alike(), m.Name}
			pools[of] = append(pools[of], s)
		}
		if then.Unit != "" {
			units[measured{DeviceKind{Unit: then.Unit, Groups: then.Groups}, m.Name}] = one{then.Cohort, s}
		}
	}
	for _, s := range run {
		label, m, ok := deviceMetricOf(s.ID)
		if !ok || m.Harness || s.role() != RoleSymptom || own[s.ID] {
			continue
		}
		if itself, had := units[measured{DeviceKind{Unit: ran[label].Unit, Groups: ran[label].Groups}, m.Name}]; had && (itself.cohort == "" || ran[label].Cohort == "" || itself.cohort == ran[label].Cohort) {
			itself.series.ID = s.ID
			out = append(out, itself.series)
			continue
		}
		if pool := pools[measured{ran[label].alike(), m.Name}]; len(pool) > 0 {
			out, matched = append(out, cohortSeries(s.ID, pool)), append(matched, label)
			continue
		}
		unmatched = append(unmatched, label)
	}
	return out, uniqueSorted(matched), uniqueSorted(unmatched)
}

// cohortSeries stands for a device the baseline did not drive, from those of its
// kind that it did: the values of the one nearest their middle, moved to it, so
// that they vary as one device's do, and in Between how far a device usually lies
// from there. The values of several devices are never mixed: neither their
// buckets nor an average of them would say how one device varies.
func cohortSeries(id string, pool []Series) Series {
	most := 0
	usual := make([]float64, len(pool))
	for i, s := range pool {
		usual[i] = medianOf(pointValues(slices.DeleteFunc(slices.Clone(s.Points), func(p SeriesPoint) bool { return !usableForSeries(s, p) })))
		most = max(most, len(s.Points))
	}
	n, middle, variance := float64(len(pool)), 0.0, 0.0
	for _, v := range usual {
		middle += v / n
	}
	for _, v := range usual {
		variance += (v - middle) * (v - middle)
	}
	spread := DeviceMinSpread * math.Abs(middle)
	if n > 1 {
		spread = math.Max(spread, math.Sqrt(variance/(n-1)))
	}
	best := -1
	for i, s := range pool {
		if 2*len(s.Points) >= most && (best < 0 || math.Abs(usual[i]-middle) < math.Abs(usual[best]-middle)) {
			best = i
		}
	}
	out := pool[best]
	out.ID, out.Points = id, slices.Clone(out.Points)
	// The middle of few devices is itself one draw.
	out.Between = spread * math.Sqrt(1+1/n)
	if usual[best] > 0 {
		for i := range out.Points {
			out.Points[i].Value *= middle / usual[best]
		}
	}
	return out
}
