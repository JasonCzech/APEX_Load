package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/protocol"
)

func TestCohortBandwidthTextKeepsSymmetricCohortsAsBefore(t *testing.T) {
	for _, tc := range []struct {
		upload int
		want   string
	}{
		{0, "1600"},       // symmetric, recorded before upload rates existed too
		{768, "1600/768"}, // asymmetric
		{-1, "1600/0"},    // upload unlimited
	} {
		got := cohortBandwidthText(&protocol.BrowserRuntimeCohort{NetworkBandwidthKbps: 1600, NetworkUploadKbps: tc.upload})
		if got != tc.want {
			t.Fatalf("upload %d: bandwidth text = %q, want %q", tc.upload, got, tc.want)
		}
	}
}
