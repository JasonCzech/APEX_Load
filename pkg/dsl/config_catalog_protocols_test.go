package dsl

import (
	"flag"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

var updateCatalogProtocols = flag.Bool("update", false, "update the reviewed config catalog protocol sets")

const catalogProtocolsGolden = "testdata/config_catalog_protocols.golden"

// catalogProtocolSnapshot renders every catalog row's Protocols, one row per
// line, sorted by path. An empty set means the row applies to every protocol.
func catalogProtocolSnapshot() string {
	lines := make([]string, 0, len(ConfigCatalog()))
	for _, entry := range ConfigCatalog() {
		sorted := slices.Clone(entry.Protocols)
		slices.Sort(sorted)
		protocols := strings.Join(sorted, ",")
		if protocols == "" {
			protocols = "(all)"
		}
		lines = append(lines, entry.Path+"\t"+protocols)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

// The protocol set decides where a setting is offered (import settings,
// Author, scenario overrides) and where it is accepted, so widening or
// narrowing one is a reviewed change: it must update the checked-in snapshot.
func TestConfigCatalogProtocolSetsMatchReviewedSnapshot(t *testing.T) {
	actual := catalogProtocolSnapshot()
	path := filepath.FromSlash(catalogProtocolsGolden)
	if *updateCatalogProtocols {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(actual), 0o644); err != nil {
			t.Fatalf("update %s: %v", path, err)
		}
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (run go test ./pkg/dsl -run TestConfigCatalogProtocolSetsMatchReviewedSnapshot -update)", path, err)
	}
	want := strings.Split(string(raw), "\n")
	got := strings.Split(actual, "\n")
	wantByPath := map[string]string{}
	for _, line := range want {
		if key, value, ok := strings.Cut(line, "\t"); ok {
			wantByPath[key] = value
		}
	}
	gotByPath := map[string]string{}
	for _, line := range got {
		if key, value, ok := strings.Cut(line, "\t"); ok {
			gotByPath[key] = value
		}
	}
	for key, value := range gotByPath {
		reviewed, ok := wantByPath[key]
		switch {
		case !ok:
			t.Errorf("%s: new catalog row with protocols %s is not in %s", key, value, catalogProtocolsGolden)
		case reviewed != value:
			t.Errorf("%s: protocols %s, reviewed snapshot %s", key, value, reviewed)
		}
	}
	for key := range wantByPath {
		if _, ok := gotByPath[key]; !ok {
			t.Errorf("%s: row removed from the catalog but still in %s", key, catalogProtocolsGolden)
		}
	}
	if t.Failed() {
		t.Log("review the protocol change, then run go test ./pkg/dsl -run TestConfigCatalogProtocolSetsMatchReviewedSnapshot -update")
	}
}
