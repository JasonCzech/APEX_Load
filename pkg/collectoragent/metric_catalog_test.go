package collectoragent

import (
	"sort"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
)

func catalogPairs(entries []analysis.MetricSLACatalogEntry) map[string]string {
	out := map[string]string{}
	for _, entry := range entries {
		out[entry.Metric] = entry.Unit
	}
	return out
}

// localPackUnits mirrors the job path: local pack samples get
// localMetricUnit, then analysis.NormalizeUnit.
func localPackUnits(t *testing.T, samples map[string]float64) map[string]string {
	t.Helper()
	out := map[string]string{}
	for name := range samples {
		unit := localMetricUnit(name)
		if unit != "" {
			normalized, _, err := analysis.NormalizeUnit(unit)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			unit = normalized
		}
		out[name] = unit
	}
	return out
}

func assertCatalog(t *testing.T, pack string, emitted map[string]string) {
	t.Helper()
	catalog := catalogPairs(FixedPackMetrics()[pack])
	if len(catalog) != len(emitted) {
		t.Fatalf("%s: catalogue %v, emitted %v", pack, catalog, emitted)
	}
	for name, unit := range emitted {
		if catalog[name] != unit {
			t.Fatalf("%s %s: catalogue unit %q, emitted %q", pack, name, catalog[name], unit)
		}
	}
	names := make([]string, 0, len(catalog))
	for _, entry := range FixedPackMetrics()[pack] {
		if entry.DisplayName == "" {
			t.Fatalf("%s %s has no display name", pack, entry.Metric)
		}
		names = append(names, entry.Metric)
	}
	if !sort.StringsAreSorted(names) {
		t.Fatalf("%s entries are not sorted: %v", pack, names)
	}
}

func TestFixedPackCatalogMatchesEmittedSamples(t *testing.T) {
	assertCatalog(t, "go-runtime", localPackUnits(t, goRuntimeSamples()))
	linux := map[string]float64{}
	for _, name := range linuxHostMetricNames {
		linux[name] = 1
	}
	assertCatalog(t, "linux-hosts", localPackUnits(t, linux))

	body := "0.10 0.20 0.30 1/100 42\nMemTotal: 1000 kB\nMemAvailable: 500 kB\n123.4 99.0"
	points, err := parseLinuxCommandPack(body, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	ssh := map[string]string{}
	for i := range points {
		if err := normalizeAdapterPoint(&points[i]); err != nil {
			t.Fatal(err)
		}
		ssh[points[i].MetricName] = points[i].Unit
	}
	assertCatalog(t, "ssh-linux", ssh)

	for _, pack := range DynamicMetricPacks {
		if !analysis.KnownMetricSLAPack(pack) {
			t.Fatalf("dynamic pack %s is not a known metric SLA pack", pack)
		}
	}
	for pack := range FixedPackMetrics() {
		if !analysis.KnownMetricSLAPack(pack) {
			t.Fatalf("fixed pack %s is not a known metric SLA pack", pack)
		}
	}
}
