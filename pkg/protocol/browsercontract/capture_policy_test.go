package browsercontract

import "testing"

func TestNormalizeScreenshotCapture(t *testing.T) {
	for _, tc := range []struct {
		value, want string
		ok          bool
	}{
		{"", "on_error", true},
		{"on_error", "on_error", true},
		{"on_failure", "on_error", true},
		{"per_action", "per_action", true},
		{" Always ", "per_action", true},
		{"off", "off", true},
		{"none", "off", true},
		{"disabled", "off", true},
		{"every_step", "on_error", false},
	} {
		if got, ok := NormalizeScreenshotCapture(tc.value); got != tc.want || ok != tc.ok {
			t.Errorf("NormalizeScreenshotCapture(%q) = %q, %v; want %q, %v", tc.value, got, ok, tc.want, tc.ok)
		}
	}
}
