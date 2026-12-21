package protocol

import (
	"bytes"
	"strings"
	"testing"
)

// The sessions sidecar round-trips and refuses anything it would not have
// written.
func TestDeviceEvidenceSessionsSidecarRoundTrip(t *testing.T) {
	sessions := []DeviceEvidenceSession{
		{Recording: strings.Repeat("a", 32), Group: "Mobile", VUserID: 1, Record: map[string]any{"provider": "generic"},
			Artifacts: []DeviceEvidenceArtifactEntry{{Name: "device_video_" + strings.Repeat("a", 32) + "_00001.mp4", Kind: ArtifactDeviceVideo, Sequence: 1, IndexErrorMs: 90, Index: []DeviceVideoIndexEntry{{Step: 1, Action: "Open <home>"}}}}},
		{Recording: strings.Repeat("b", 32), Group: "Mobile", VUserID: 2},
	}
	var buf bytes.Buffer
	if err := WriteDeviceEvidenceSessions(&buf, sessions); err != nil {
		t.Fatal(err)
	}
	if strings.Count(buf.String(), "\n") != 2 || !strings.Contains(buf.String(), "<home>") {
		t.Fatalf("sidecar %q", buf.String())
	}
	read, err := ReadDeviceEvidenceSessions(bytes.NewReader(buf.Bytes()))
	if err != nil || len(read) != 2 || read[0].Artifacts[0].IndexErrorMs != 90 || read[0].Artifacts[0].Index[0].Action != "Open <home>" {
		t.Fatalf("read %+v: %v", read, err)
	}
	for name, content := range map[string]string{
		"unknown field":     `{"recording":"` + strings.Repeat("a", 32) + `","extra":1}` + "\n",
		"invalid recording": `{"recording":"../x"}` + "\n",
		"not json":          "{\n",
	} {
		if _, err := ReadDeviceEvidenceSessions(strings.NewReader(content)); err == nil {
			t.Errorf("%s was read", name)
		}
	}
	var many bytes.Buffer
	extra := make([]DeviceEvidenceSession, MaxDeviceEvidenceSessionsPerRun+1)
	for i := range extra {
		extra[i].Recording = strings.Repeat("c", 32)
	}
	if err := WriteDeviceEvidenceSessions(&many, extra); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDeviceEvidenceSessions(&many); err == nil {
		t.Fatal("a sidecar past the session limit was read")
	}
}

// The run's step index stops at MaxDeviceVideoIndexEntriesPerRun; later
// segments are still kept, without their steps, and the omission counted.
func TestDeviceEvidenceLedgerCapsTheRunIndex(t *testing.T) {
	var ledger DeviceEvidenceLedger
	ledger.IndexEntries = MaxDeviceVideoIndexEntriesPerRun - 1
	segment := DeviceArtifact{Kind: ArtifactDeviceVideo, Recording: strings.Repeat("d", 32), Sequence: 1, Index: []DeviceVideoIndexEntry{{Step: 1}, {Step: 2}, {Step: 3}}}
	ledger.Keep(segment, "first", 10)
	segment.Sequence = 2
	ledger.Keep(segment, "second", 10)
	artifacts := ledger.Sessions[0].Artifacts
	if len(artifacts) != 2 || len(artifacts[0].Index) != 1 || !artifacts[0].IndexTruncated || len(artifacts[1].Index) != 0 || !artifacts[1].IndexTruncated {
		t.Fatalf("artifacts %+v", artifacts)
	}
	if ledger.IndexEntries != MaxDeviceVideoIndexEntriesPerRun || ledger.Omitted[DeviceEvidenceOmittedIndexLimit] != 2 || !ledger.Incomplete {
		t.Fatalf("ledger %d entries, omitted %v", ledger.IndexEntries, ledger.Omitted)
	}
}

// An exhausted share stays exhausted: a later refund gives nothing back,
// and a share that absorbs it is exhausted too.
func TestDeviceEvidenceShareExhaustIsSticky(t *testing.T) {
	share := NewDeviceEvidenceShare()
	if !share.Use(10 << 20) {
		t.Fatal("a first artifact did not fit")
	}
	share.Exhaust()
	share.Refund(10 << 20)
	if share.Remaining() != 0 || share.Use(1) {
		t.Fatalf("an exhausted share has %d bytes after a refund", share.Remaining())
	}
	bound := NewDeviceEvidenceShare()
	bound.Absorb(share)
	bound.Refund(1 << 20)
	if bound.Remaining() != 0 {
		t.Fatalf("a share that absorbed an exhausted one has %d bytes", bound.Remaining())
	}
}
