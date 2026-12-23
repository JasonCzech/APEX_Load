package browser

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// sharedConfigKeyCatalogPaths maps every flattened config key the adapter
// reads from outside config.browser to the catalog row it comes from. The
// editors offer a browser script exactly these shared rows (and hide the HTTP
// proxy, TLS, auth and timeout rows the adapter never reads), so a key added
// here must be catalogued for the browser protocol.
var sharedConfigKeyCatalogPaths = map[string]string{
	"base_url":                              "config.base_url",
	"http_errors_as_warnings":               "config.http.http_errors_as_warnings",
	"web_download_filters_mode":             "config.web_runtime.download_filters.mode",
	"web_download_filters_hosts":            "config.web_runtime.download_filters.hosts",
	"web_network_simulation_mode":           "config.web_runtime.network_simulation.mode",
	"web_network_simulation_preset":         "config.web_runtime.network_simulation.preset",
	"web_network_simulation_bandwidth_kbps": "config.web_runtime.network_simulation.bandwidth_kbps",
	"web_network_simulation_download_kbps":  "config.web_runtime.network_simulation.download_kbps",
	"web_network_simulation_upload_kbps":    "config.web_runtime.network_simulation.upload_kbps",
	"web_network_simulation_latency_ms":     "config.web_runtime.network_simulation.latency_ms",
	// self_heal is a step-level replay switch, not a runtime setting row.
	"self_heal": "",
}

func TestAdapterReadsOnlyCataloguedSharedSettings(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	keyRead := regexp.MustCompile(`config\["([a-z0-9_]+)"\]|Config(?:Int|String|Bool|Float)?\(config, "([a-z0-9_]+)"\)`)
	read := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range keyRead.FindAllStringSubmatch(string(source), -1) {
			key := match[1] + match[2]
			if !strings.HasPrefix(key, "browser_") {
				read[key] = true
			}
		}
	}
	var got, want []string
	for key := range read {
		got = append(got, key)
	}
	for key := range sharedConfigKeyCatalogPaths {
		want = append(want, key)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("adapter reads shared config keys %v, want %v (map each new key to its catalog row)", got, want)
	}
	browserRows := map[string]bool{}
	for _, entry := range dsl.ConfigCatalogForFilter("browser", "") {
		browserRows[entry.Path] = true
	}
	for key, path := range sharedConfigKeyCatalogPaths {
		if path != "" && !browserRows[path] {
			t.Errorf("adapter reads %s (%s), which the catalog does not list for the browser protocol", key, path)
		}
	}
}
