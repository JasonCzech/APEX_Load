package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserRuntimeCohortUploadKeepsSymmetricDigest(t *testing.T) {
	symmetric := &BrowserRuntimeCohort{Version: 1, NetworkLatencyMS: 20, NetworkBandwidthKbps: 100000}
	body, err := json.Marshal(symmetric)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "network_upload_kbps") {
		t.Fatalf("symmetric cohort JSON names an upload rate: %s", body)
	}
	asymmetric := *symmetric
	asymmetric.NetworkUploadKbps = 20000
	if BrowserRuntimeCohortDigest(symmetric) == BrowserRuntimeCohortDigest(&asymmetric) {
		t.Fatal("cohorts that differ only in upload rate share a digest")
	}
	if !asymmetric.Valid() {
		t.Fatal("asymmetric cohort rejected")
	}
	asymmetric.NetworkUploadKbps = -1
	if !asymmetric.Valid() {
		t.Fatal("unlimited upload (-1) rejected")
	}
	if BrowserRuntimeCohortDigest(symmetric) == BrowserRuntimeCohortDigest(&asymmetric) {
		t.Fatal("a limited download with unlimited upload shares a symmetric link's digest")
	}
	asymmetric.NetworkUploadKbps = -2
	if asymmetric.Valid() {
		t.Fatal("upload rate below -1 accepted")
	}
	// One link, one record: forms a producer never writes are refused.
	asymmetric.NetworkUploadKbps = asymmetric.NetworkBandwidthKbps
	if asymmetric.Valid() {
		t.Fatal("upload equal to download accepted; a symmetric link records no upload")
	}
	unlimited := BrowserRuntimeCohort{Version: 1, NetworkUploadKbps: -1}
	if unlimited.Valid() {
		t.Fatal("unlimited upload beside an unlimited download accepted; that link records no upload")
	}
}
