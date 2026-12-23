package httpcontract

import (
	"slices"
	"testing"
)

func TestResolveNetworkProfilePresets(t *testing.T) {
	want := map[string]NetworkLink{
		"56k":       {LatencyMS: 120, DownloadKbps: 56, UploadKbps: 56},
		"dsl":       {LatencyMS: 50, DownloadKbps: 1536, UploadKbps: 1536},
		"t1":        {LatencyMS: 20, DownloadKbps: 1544, UploadKbps: 1544},
		"10mbps":    {LatencyMS: 5, DownloadKbps: 10240, UploadKbps: 10240},
		"3g":        {LatencyMS: 150, DownloadKbps: 1600, UploadKbps: 768},
		"4g":        {LatencyMS: 85, DownloadKbps: 9000, UploadKbps: 9000},
		"lte":       {LatencyMS: 35, DownloadKbps: 12000, UploadKbps: 12000},
		"5g_sub6":   {LatencyMS: 20, DownloadKbps: 100000, UploadKbps: 20000},
		"5g_mmwave": {LatencyMS: 10, DownloadKbps: 1000000, UploadKbps: 50000},
		"fiber":     {LatencyMS: 2, DownloadKbps: 1000000, UploadKbps: 1000000},
	}
	names := NetworkPresetNames()
	if len(names) != len(want) || !slices.Equal(names[:4], []string{"56k", "dsl", "t1", "10mbps"}) {
		t.Fatalf("preset names = %v, want the four original presets first and %d in all", names, len(want))
	}
	for _, name := range names {
		// Preset mode ignores explicit values.
		if got := ResolveNetworkLink("preset", " "+name+" ", 999, 999, 999, 999); got != want[name] {
			t.Fatalf("preset %s = %+v, want %+v", name, got, want[name])
		}
	}
	if got := ResolveNetworkLink("preset", "cable", 0, 0, 0, 0); got != (NetworkLink{}) {
		t.Fatalf("unknown preset = %+v, want unshaped", got)
	}
	if got := ResolveNetworkLink("max", "3g", 10, 10, 10, 10); got != (NetworkLink{}) {
		t.Fatalf("max mode = %+v, want unshaped", got)
	}
}

func TestNetworkSimulationDirectionOverridesBandwidth(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		bandwidth, download, upload int
		wantDownload, wantUpload    int
	}{
		{"shared", 800, 0, 0, 800, 800},
		{"upload only", 800, 0, 80, 800, 80},
		{"download only", 800, 1600, 0, 1600, 800},
		{"both directions", 800, 1600, 80, 1600, 80},
		{"directions alone", 0, 1600, 0, 1600, 0},
	} {
		got := ResolveNetworkLink("custom", "", 40, tc.bandwidth, tc.download, tc.upload)
		if got.LatencyMS != 40 || got.DownloadKbps != tc.wantDownload || got.UploadKbps != tc.wantUpload {
			t.Fatalf("%s: link = %+v, want latency 40, down %d, up %d", tc.name, got, tc.wantDownload, tc.wantUpload)
		}
	}
	if !NetworkShapingActive("custom", "", 0, 0, 0, 64, 0, 0) {
		t.Fatal("an upload rate alone must count as shaping")
	}
	if NetworkShapingActive("custom", "", 0, 0, 0, 0, 0, 0) {
		t.Fatal("custom mode with no values must not count as shaping")
	}
}
