package dynatrace

import "testing"

func TestMerged(t *testing.T) {
	for selector, want := range map[string][2]bool{
		"builtin:host.cpu.usage":                                                         {},
		"builtin:host.cpu.usage:splitBy():avg":                                           {true, false},
		`builtin:host.disk.utilTime:merge("dt.entity.disk"):max`:                         {true, false},
		`builtin:host.cpu.usage:filter(eq("dt.entity.host","HOST-1")):splitBy():avg`:     {true, true},
		`builtin:host.cpu.usage:filter(eq("dt.entity.host_group","HG-1")):splitBy():avg`: {true, false},
	} {
		if merged, onePlace := Merged(selector); [2]bool{merged, onePlace} != want {
			t.Errorf("%s: %v %v", selector, merged, onePlace)
		}
	}
}

func TestBaseMetricReadsTheKeyOfASelector(t *testing.T) {
	for _, tc := range []struct {
		selector, key string
		own, ok       bool
	}{
		{"builtin:host.cpu.usage", "builtin:host.cpu.usage", true, true},
		{`builtin:host.cpu.idle:filter(eq("a",":sum")):splitBy("dt.entity.host"):avg`, "builtin:host.cpu.idle", true, true},
		{`"builtin:host.mem.avail.pct":min`, "builtin:host.mem.avail.pct", true, true},
		{"builtin:host.mem.avail.bytes:avg:toUnit(Byte,MegaByte)", "builtin:host.mem.avail.bytes", false, true},
		{"builtin:service.requestCount.total:sum:rate(1m)", "builtin:service.requestCount.total", false, true},
		{"builtin:host.cpu.usage:count", "", false, false},
		{"Hardware Resources|CPU|%Busy", "", false, false},
		{"", "", false, false},
	} {
		if key, own, ok := BaseMetric(tc.selector); key != tc.key || own != tc.own || ok != tc.ok {
			t.Errorf("%q: %q %v %v", tc.selector, key, own, ok)
		}
	}
}
