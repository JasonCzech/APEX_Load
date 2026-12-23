package deviceprovider

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Two phones of one model keep apart: by their tags when the server reports
// udids, else by their place in the list. An emulator's serial is the same on
// every host, so its tag is not enough. A renewal and an evidence round
// trip change neither.
func TestDeviceLabelsAreStableForDuplicateModels(t *testing.T) {
	provider, _ := Lookup(Local)
	open := func(position, count int, udid string) SessionRecord {
		returned := map[string]any{"platformName": "Android", "platformVersion": "16", "deviceModel": "Pixel 8"}
		if udid != "" {
			returned["udid"] = udid
		}
		return provider.Describe("s1", returned).WithDeviceEntry(DeviceEntry{DeviceSelector: DeviceSelector{Name: writtenUDID}, Index: position, Count: count}, returned)
	}
	for _, tc := range []struct {
		name            string
		position, count int
		udid            string
		want            string
	}{
		{"udid", 1, 2, writtenUDID, "Pixel 8 · Android 16 · " + DeviceTag(writtenUDID)},
		{"another udid", 2, 2, "R5CT999", "Pixel 8 · Android 16 · " + DeviceTag("R5CT999")},
		{"an emulator on one host", 1, 2, "emulator-5554", "Pixel 8 · Android 16 · " + DeviceTag("emulator-5554") + " · #1"},
		{"an emulator on another", 2, 2, "emulator-5554", "Pixel 8 · Android 16 · " + DeviceTag("emulator-5554") + " · #2"},
		{"the only emulator", 1, 1, "emulator-5554", "Pixel 8 · Android 16 · " + DeviceTag("emulator-5554")},
		{"an emulator without a list", 0, 0, "emulator-5554", "Pixel 8 · Android 16 · " + DeviceTag("emulator-5554")},
		{"first without a udid", 1, 2, "", "Pixel 8 · Android 16 · #1"},
		{"second without a udid", 2, 2, "", "Pixel 8 · Android 16 · #2"},
		{"the only entry", 1, 1, "", "Pixel 8 · Android 16"},
		{"no list", 0, 0, "", "Pixel 8 · Android 16"},
	} {
		record := open(tc.position, tc.count, tc.udid)
		if record.DeviceLabel != tc.want {
			t.Errorf("%s: label %q, want %q", tc.name, record.DeviceLabel, tc.want)
		}
		if renewed := open(tc.position, tc.count, tc.udid); !renewed.Equal(record) {
			t.Errorf("%s: a renewal changed the record to %+v", tc.name, renewed)
		}
		if back, ok := RecordFromEvidence(record.Evidence()); !ok || !back.Equal(record) || back.DeviceLabel != tc.want {
			t.Errorf("%s: read back as %+v", tc.name, back)
		}
	}

	// The position outlives what a device cloud's API adds, and a long label
	// is cut ahead of it.
	unnamed := SessionRecord{Provider: Kobiton, Platform: "Android"}.WithDeviceEntry(DeviceEntry{Index: 12, Count: 20}, nil)
	filled := unnamed.fillDevice(strings.Repeat("m", 60), strings.Repeat("9", 60))
	if unnamed.DeviceLabel != "Android · #12" || !strings.HasSuffix(filled.DeviceLabel, "… · #12") || utf8.RuneCountInString(filled.DeviceLabel) > maxLabelRunes {
		t.Fatalf("labels %q and %q", unnamed.DeviceLabel, filled.DeviceLabel)
	}
}
