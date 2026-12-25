package protocol

import (
	"bytes"
	"fmt"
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

// The run's opt-in flag means the opt-in was used: a session whose
// pixels were kept although a secret reached the device. Setting the
// opt-in alone does not set it; an omission whose record was stripped
// still carries the reason.
func TestDeviceEvidenceLedgerNotesPixelsOnlyWhenTheOptInWasUsed(t *testing.T) {
	recording := strings.Repeat("a", 32)
	var set DeviceEvidenceLedger
	set.Keep(DeviceArtifact{Kind: ArtifactDeviceScreenshot, Recording: recording, Sequence: 1, Session: map[string]any{"provider": "generic", "pixels_opt_in": true}}, "shot", 1)
	set.Omit(DeviceArtifact{Kind: ArtifactDeviceVideo, Recording: recording, Session: map[string]any{"provider": "generic", "pixels_opt_in": true, "pixels_kept_despite": "made-up"}}, DeviceEvidenceOmittedTooLarge)
	if set.PixelsKeptAfterSecret {
		t.Fatal("an opt-in no secret reached marked the run")
	}
	var used DeviceEvidenceLedger
	used.Keep(DeviceArtifact{Kind: ArtifactDeviceScreenshot, Recording: recording, Sequence: 1, Session: map[string]any{"provider": "generic", "pixels_opt_in": true, "pixels_kept_despite": DevicePixelsWithheldSecret}}, "shot", 1)
	if !used.PixelsKeptAfterSecret {
		t.Fatal("pixels kept after a secret did not mark the run")
	}
	var stripped DeviceEvidenceLedger
	stripped.Omit(DeviceArtifact{Kind: ArtifactDeviceVideo, Recording: recording, PixelsKeptAfterSecret: DevicePixelsWithheldSecretCapability}, DeviceEvidenceOmittedHandoff)
	if !stripped.PixelsKeptAfterSecret {
		t.Fatal("an omission without its record lost the opt-in's use")
	}
}

// A ledger can list an artifact of a session it lists, or of a new one
// while it has room for one.
func TestDeviceEvidenceLedgerCanList(t *testing.T) {
	var ledger DeviceEvidenceLedger
	if ledger.CanList("not-a-recording") {
		t.Fatal("an invalid recording can be listed")
	}
	for i := range MaxDeviceEvidenceSessionsPerRun {
		recording := fmt.Sprintf("%032x", i)
		if !ledger.CanList(recording) {
			t.Fatalf("session %d cannot be listed", i)
		}
		ledger.Omit(DeviceArtifact{Kind: ArtifactDeviceVideo, Recording: recording}, DeviceEvidenceOmittedSecretWithheld)
	}
	if !ledger.CanList(fmt.Sprintf("%032x", 7)) || ledger.CanList(strings.Repeat("f", 32)) {
		t.Fatal("past the limit, a listed session lost its room or a new one gained it")
	}
}

// What a sink's refusal stops for the virtual user: everything after a
// run-wide or session_limit refusal; only its video after the archive's
// room refused a segment; nothing after it refused a screenshot or any
// per-artifact refusal.
func TestDeviceEvidenceRefusal(t *testing.T) {
	cases := []struct {
		reason, kind       string
		stopAll, stopVideo bool
	}{
		{DeviceEvidenceOmittedRunBytes, ArtifactDeviceScreenshot, true, false},
		{DeviceEvidenceOmittedArtifactLimit, ArtifactDeviceVideo, true, false},
		{DeviceEvidenceOmittedNoArchive, ArtifactDeviceVideo, true, false},
		{DeviceEvidenceOmittedSessionLimit, ArtifactDeviceScreenshot, true, false},
		{DeviceEvidenceOmittedArchiveQuota, ArtifactDeviceVideo, false, true},
		{DeviceEvidenceOmittedArchiveQuota, ArtifactDeviceScreenshot, false, false},
		{DeviceEvidenceOmittedTooLarge, ArtifactDeviceVideo, false, false},
		{DeviceEvidenceOmittedDuplicate, ArtifactDeviceVideo, false, false},
	}
	for _, tc := range cases {
		stopAll, stopVideo := DeviceEvidenceRefusal(fmt.Errorf("wrapped: %w", &DeviceEvidenceOmissionError{Reason: tc.reason}), tc.kind)
		if stopAll != tc.stopAll || stopVideo != tc.stopVideo {
			t.Errorf("%s %s: stopAll %t stopVideo %t", tc.reason, tc.kind, stopAll, stopVideo)
		}
	}
	if stopAll, stopVideo := DeviceEvidenceRefusal(fmt.Errorf("closed"), ArtifactDeviceVideo); stopAll || stopVideo {
		t.Error("an error that is no refusal stopped recording")
	}
}

// A stopped video is sticky and joins the share that absorbs it; the
// budget is untouched.
func TestDeviceEvidenceShareStopVideo(t *testing.T) {
	early := NewDeviceEvidenceShare()
	early.StopVideo()
	bound := NewDeviceEvidenceShare()
	if bound.VideoStopped() {
		t.Fatal("a new share has its video stopped")
	}
	bound.Absorb(early)
	if !bound.VideoStopped() || bound.Remaining() != MaxDeviceEvidenceRunBytes || !bound.Use(1) {
		t.Fatalf("absorbed: stopped %t, %d left", bound.VideoStopped(), bound.Remaining())
	}
	var none *DeviceEvidenceShare
	none.StopVideo()
	if none.VideoStopped() {
		t.Fatal("a nil share reports its video stopped")
	}
}

// A device log is a device artifact kind: named, typed, bounded, listed
// with its description, and counted when left out, like the others.
func TestDeviceLogArtifactKind(t *testing.T) {
	recording := strings.Repeat("d", 32)
	name, err := DeviceArtifactName(ArtifactDeviceLog, recording, 2)
	if err != nil || name != "device_log_"+recording+"_00002.txt" {
		t.Fatalf("name %q: %v", name, err)
	}
	kind, parsed, sequence, ok := ParseDeviceArtifactName(name)
	if !ok || kind != ArtifactDeviceLog || parsed != recording || sequence != 2 {
		t.Fatalf("parsed %q %q %d %v", kind, parsed, sequence, ok)
	}
	for _, bad := range []string{"device_log_" + recording + "_00002.mp4", "device_log_" + recording + ".txt", "device_log_" + recording + "_00000.txt"} {
		if _, _, _, ok := ParseDeviceArtifactName(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
	if !DeviceArtifactKind(ArtifactDeviceLog) || DeviceArtifactKind("device_other") {
		t.Fatal("kinds")
	}
	if DeviceArtifactContentType(ArtifactDeviceLog) != "text/plain; charset=utf-8" || MaxDeviceArtifactBytes(ArtifactDeviceLog) != MaxDeviceLogBytes {
		t.Fatal("log content type or bound")
	}
	offset, zone := int64(250), 60
	var ledger DeviceEvidenceLedger
	info := &DeviceLogInfo{Platform: "Android", Lines: 3, DeviceLogClock: DeviceLogClock{OffsetMs: &offset, DeviceUTCOffsetMinutes: &zone}}
	ledger.Keep(DeviceArtifact{Kind: ArtifactDeviceLog, Recording: recording, Sequence: 2, Group: "Mobile", VUserID: 3, Log: info}, name, 10)
	ledger.Omit(DeviceArtifact{Kind: ArtifactDeviceLog, Recording: recording}, DeviceEvidenceOmittedArchiveQuota)
	if len(ledger.Sessions) != 1 || ledger.Sessions[0].Artifacts[0].Log == nil || ledger.Sessions[0].Artifacts[0].Log.Lines != 3 ||
		ledger.Sessions[0].Omitted[ArtifactDeviceLog][DeviceEvidenceOmittedArchiveQuota] != 1 {
		t.Fatalf("ledger %+v", ledger.Sessions)
	}
	var buf bytes.Buffer
	if err := WriteDeviceEvidenceSessions(&buf, ledger.Sessions); err != nil {
		t.Fatal(err)
	}
	read, err := ReadDeviceEvidenceSessions(bytes.NewReader(buf.Bytes()))
	if err != nil || read[0].Artifacts[0].Log == nil || *read[0].Artifacts[0].Log.OffsetMs != 250 || *read[0].Artifacts[0].Log.DeviceUTCOffsetMinutes != 60 {
		t.Fatalf("read %+v: %v", read, err)
	}
}
