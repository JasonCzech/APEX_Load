package rca

import (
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
	// LimitationDeviceCohortUnmatched: the baseline drove no device like one
	// of the run's.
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

// MatchDeviceCohorts gives a baseline a series for each symptom of a run's
// device that the baseline did not drive: the values of all its devices of that
// device's cohort, so how they differ among themselves is part of the spread.
// A device both runs drove is compared with itself. ran and had are the cohorts
// of the runs' devices by label. It returns the series to add to the baseline's,
// the labels they are of, and those of the devices the baseline drove none like.
func MatchDeviceCohorts(run []Series, ran map[string]string, base []Series, had map[string]string) (added []Series, matched, unmatched []string) {
	type measured struct{ of, metric string }
	drove, cohorts := map[string]bool{}, map[string]bool{}
	for label, cohort := range had {
		drove[label] = true
		cohorts[cohort] = cohort != ""
	}
	pools := map[measured][]Series{}
	for _, s := range base {
		label, m, ok := deviceMetricOf(s.ID)
		if !ok || m.Harness {
			continue
		}
		drove[label] = true
		if cohort := had[label]; cohort != "" && s.role() == RoleSymptom {
			pools[measured{cohort, m.Name}] = append(pools[measured{cohort, m.Name}], s)
		}
	}
	for _, s := range run {
		label, m, ok := deviceMetricOf(s.ID)
		if !ok || m.Harness || s.role() != RoleSymptom || drove[label] {
			continue
		}
		if !cohorts[ran[label]] {
			unmatched = append(unmatched, label)
			continue
		}
		if pool := pools[measured{ran[label], m.Name}]; len(pool) > 0 {
			added, matched = append(added, pooledSeries(s.ID, pool)), append(matched, label)
		}
	}
	return added, uniqueSorted(matched), uniqueSorted(unmatched)
}

// pooledSeries holds the values of several devices side by side, each still of
// one device.
func pooledSeries(id string, pool []Series) Series {
	out := pool[0]
	out.ID, out.Points = id, nil
	for _, s := range pool {
		out.Bucket = max(out.Bucket, s.Bucket)
		out.Dispersion, out.Noise = max(out.Dispersion, s.Dispersion), max(out.Noise, s.Noise)
		out.Points = append(out.Points, s.Points...)
	}
	slices.SortStableFunc(out.Points, func(a, b SeriesPoint) int { return a.At.Compare(b.At) })
	return out
}
