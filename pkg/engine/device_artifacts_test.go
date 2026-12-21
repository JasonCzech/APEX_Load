package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// hubSecretConfig is a run whose only secret-store value is the device
// cloud's access key, used in the hub URL.
func hubSecretConfig(t *testing.T) *RedactionConfig {
	t.Helper()
	config, err := withRuntimeSecretValueOverlay(&RedactionConfig{}, []string{"synthetic-hub-key-41"}, []string{"script-literal-pin"})
	if err != nil {
		t.Fatal(err)
	}
	if !config.HasRuntimeSecretMaterial() {
		t.Fatal("premise: the hub key is runtime secret material")
	}
	return config
}

func TestContainsPlatformSecretValueIgnoresScriptLiterals(t *testing.T) {
	config := hubSecretConfig(t)
	if !config.ContainsPlatformSecretValue("https://user:synthetic-hub-key-41@hub.example.test/wd/hub") {
		t.Fatal("a secret-store value is not found")
	}
	if config.ContainsPlatformSecretValue("script-literal-pin") || config.ContainsPlatformSecretValue("hello") || config.ContainsPlatformSecretValue("") {
		t.Fatal("a script literal or plain text counts as a secret-store value")
	}
	config = ensureDynamicSecretRegistry(config)
	config.RegisterDynamicSecrets("oauth:access_token", []string{"synthetic-minted-token-9"})
	if !config.ContainsPlatformSecretValue("Bearer synthetic-minted-token-9") {
		t.Fatal("a runtime-minted secret is not found")
	}
	if !unavailableRuntimePublicationConfig.ContainsPlatformSecretValue("anything") {
		t.Fatal("a config that cannot publish does not fail closed")
	}
}

// The probe the engine binds is the platform-value test.
func TestDeviceSecretProbeIsBound(t *testing.T) {
	config := hubSecretConfig(t)
	proto := &probedProtocol{}
	bindProtocolRuntimeRedaction(proto, func() *RedactionConfig { return config })
	if proto.probe == nil || !proto.probe("pin synthetic-hub-key-41") || proto.probe("script-literal-pin") {
		t.Fatal("the device secret probe is not the platform-value test")
	}
}

type probedProtocol struct {
	scriptedResultProtocol
	probe protocol.PlatformValueProbe
}

func (p *probedProtocol) SetRuntimeDeviceSecretProbe(probe protocol.PlatformValueProbe) {
	p.probe = probe
}

func TestHubOnlySecretDoesNotWithholdPixels(t *testing.T) {
	config := hubSecretConfig(t)
	result := &protocol.Result{DependencyType: "appium", ScreenshotBase64: "iVBORw0KGgo=", DevicePixelsSafe: true}
	scrubSensitiveResult(result, config)
	if result.ScreenshotBase64 == "" {
		t.Fatal("an Appium screenshot the protocol vouched for was cleared by a hub-only secret")
	}
	// Without the protocol's mark the screenshot fails closed, as before.
	unmarked := &protocol.Result{DependencyType: "appium", ScreenshotBase64: "iVBORw0KGgo="}
	scrubSensitiveResult(unmarked, config)
	if unmarked.ScreenshotBase64 != "" {
		t.Fatal("an Appium screenshot without the pixels-safe mark was kept")
	}
}

func TestNonAppiumScreenshotRedactionUnchanged(t *testing.T) {
	config := hubSecretConfig(t)
	for _, dependency := range []string{"browser", "truclient", ""} {
		result := &protocol.Result{DependencyType: dependency, ScreenshotBase64: "iVBORw0KGgo=", DevicePixelsSafe: true, Snapshot: &protocol.ErrorSnapshot{ScreenshotBase64: "iVBORw0KGgo="}}
		scrubSensitiveResult(result, config)
		if result.ScreenshotBase64 != "" || result.Snapshot.ScreenshotBase64 != "" {
			t.Fatalf("a %q screenshot was kept on a protocol's own say-so", dependency)
		}
	}
	// With no runtime secret material every screenshot stays.
	result := &protocol.Result{DependencyType: "browser", ScreenshotBase64: "iVBORw0KGgo="}
	scrubSensitiveResult(result, &RedactionConfig{})
	if result.ScreenshotBase64 == "" {
		t.Fatal("a screenshot was cleared without secret material")
	}
}

// The screenshot artifact's evidence key survives the run evidence
// scrubber.
func TestDeviceScreenshotEvidenceKeySurvivesScrubbing(t *testing.T) {
	name, err := protocol.DeviceArtifactName(protocol.ArtifactDeviceScreenshot, "0123456789abcdef0123456789abcdef", 3)
	if err != nil {
		t.Fatal(err)
	}
	evidence := map[string]any{protocol.DeviceScreenshotEvidenceKey: map[string]any{"artifact": name, "step": 4}}
	for _, config := range []*RedactionConfig{hubSecretConfig(t), {}} {
		scrubbed := scrubSensitiveProtocolEvidence(evidence, config)
		named, _ := scrubbed[protocol.DeviceScreenshotEvidenceKey].(map[string]any)
		if named["artifact"] != name {
			t.Fatalf("the screenshot evidence was scrubbed to %v", scrubbed)
		}
	}
}

type deviceArtifactProtocol struct {
	scriptedResultProtocol
	artifacts []protocol.DeviceArtifact
	share     *protocol.DeviceEvidenceShare
	handoff   protocol.DeviceArtifactHandoff
	finished  bool
}

func (p *deviceArtifactProtocol) BindDeviceEvidence(share *protocol.DeviceEvidenceShare, handoff protocol.DeviceArtifactHandoff) {
	p.share, p.handoff = share, handoff
}

func (p *deviceArtifactProtocol) FinishDeviceArtifacts(context.Context) {
	p.finished = true
	out := p.artifacts
	p.artifacts = nil
	if p.handoff == nil {
		for i := range out {
			protocol.DiscardDeviceArtifact(&out[i])
		}
		return
	}
	p.handoff(out)
}

type deviceArtifactSink struct {
	artifacts []protocol.DeviceArtifact
	contents  [][]byte
}

func (s *deviceArtifactSink) RecordResult(*protocol.Result) error { return nil }

func (s *deviceArtifactSink) RecordDeviceArtifact(artifact protocol.DeviceArtifact) error {
	s.artifacts = append(s.artifacts, artifact)
	data, _ := os.ReadFile(artifact.Path)
	s.contents = append(s.contents, data)
	return nil
}

func TestDeviceArtifactsHandedOffScrubbedAndScratchRemoved(t *testing.T) {
	config, err := NewRedactionConfig([]RedactionRule{{Pattern: "customer-[0-9]+", Replacement: "CUSTOMER"}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "video-1")
	if err := os.WriteFile(path, []byte("\x00\x00\x00\x10ftypisom"), 0o600); err != nil {
		t.Fatal(err)
	}
	reserved := protocol.ReserveDeviceScratch(12)
	inUse := protocol.DeviceScratchInUse()
	proto := &deviceArtifactProtocol{artifacts: []protocol.DeviceArtifact{
		{Kind: protocol.ArtifactDeviceVideo, Path: path, Recording: "0123456789abcdef0123456789abcdef", Sequence: 1, Bytes: 12, ScratchReserved: reserved,
			Index:   []protocol.DeviceVideoIndexEntry{{Step: 1, Action: "Open customer-42", OffsetMs: 10}},
			Session: map[string]any{"provider": deviceprovider.Generic, "device_label": "Pixel customer-42", "pixels_withheld": protocol.DevicePixelsWithheldSecret, "pixels_opt_in": true, "pixels_kept_despite": protocol.DevicePixelsWithheldSecret}},
		{Kind: protocol.ArtifactDeviceScreenshot, Recording: "0123456789abcdef0123456789abcdef", OmittedReason: protocol.DeviceEvidenceOmittedSecretWithheld},
	}}
	sink := &deviceArtifactSink{}
	vu := &VUser{ID: 5, Group: "Mobile", RedactionConfig: config, Proto: proto, ResultSink: sink}
	vu.bindRuntimeTextRedactor()
	if proto.handoff == nil || proto.share == nil || proto.share != vu.deviceEvidenceShare() {
		t.Fatal("the virtual user's share and handoff were not bound")
	}
	vu.finishDeviceArtifacts(context.Background())
	if len(sink.artifacts) != 2 || string(sink.contents[0][4:8]) != "ftyp" {
		t.Fatalf("handed over %+v", sink.artifacts)
	}
	video := sink.artifacts[0]
	if video.Group != "Mobile" || video.VUserID != 5 || video.Index[0].Action != "Open CUSTOMER" || strings.Contains(video.Session["device_label"].(string), "customer-42") {
		t.Fatalf("the artifact's text was not scrubbed: %+v", video)
	}
	// The pixel rule's keys name a secret but carry none: they survive.
	if video.Session["pixels_withheld"] != protocol.DevicePixelsWithheldSecret || video.Session["pixels_opt_in"] != true || video.Session["pixels_kept_despite"] != protocol.DevicePixelsWithheldSecret {
		t.Fatalf("the pixel rule's record keys were scrubbed: %+v", video.Session)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || protocol.DeviceScratchInUse() != inUse-reserved {
		t.Fatalf("the scratch file stayed after the handoff (%v) or kept its space", err)
	}

	// Without a sink that keeps them (a replay, a shakeout) no handoff is
	// bound: the protocol records nothing.
	bare := &deviceArtifactProtocol{}
	replay := &VUser{ID: 6, RedactionConfig: config, Proto: bare, ResultSink: &deviceLogSink{}}
	replay.bindRuntimeTextRedactor()
	if bare.handoff != nil || bare.share == nil {
		t.Fatal("a run without a device artifact sink was given a handoff")
	}
}

// A parallel branch binds its parent's share and sends its evidence to the
// parent's sink.
func TestParallelBranchBindsParentDeviceShare(t *testing.T) {
	sink := &deviceArtifactSink{}
	parent := &VUser{ID: 7, Proto: &deviceArtifactProtocol{}, ResultSink: sink, RedactionConfig: &RedactionConfig{}}
	parent.bindRuntimeTextRedactor()
	branchProto := &deviceArtifactProtocol{}
	branch := &VUser{ID: 7, Proto: branchProto, ResultSink: &deviceLogSink{}, RedactionConfig: &RedactionConfig{}}
	branch.deviceShare.Store(parent.deviceEvidenceShare())
	branch.deviceArtifactTarget = parent.deviceArtifactSink()
	branch.bindRuntimeTextRedactor()
	if branchProto.share != parent.deviceEvidenceShare() || branchProto.handoff == nil {
		t.Fatal("the branch did not bind the parent's share and sink")
	}
	branchProto.share.Withhold(protocol.DevicePixelsWithheldSecret)
	if parent.Proto.(*deviceArtifactProtocol).share.Withheld() == "" {
		t.Fatal("a secret on the branch did not withhold the parent's pixels")
	}
}

// The device probe finds a secret-store value in the spellings it reaches
// the device in: URL-escaped in a deep link, base64 in a clipboard.
func TestDeviceProbeMatchesURLEncodedSecretInDeepLink(t *testing.T) {
	secret := "synthetic pin/7+x&y"
	config, err := withRuntimeSecretValueOverlay(&RedactionConfig{}, []string{secret}, nil)
	if err != nil {
		t.Fatal(err)
	}
	deepLink := "apexdemo://login?pin=" + url.QueryEscape(secret)
	if strings.Contains(deepLink, secret) {
		t.Fatal("premise: the deep link spells the secret escaped")
	}
	if !config.ContainsPlatformSecretValue(deepLink) {
		t.Fatal("a URL-escaped secret in a deep link was not found")
	}
	if config.ContainsPlatformSecretValue("apexdemo://login?pin=1234") {
		t.Fatal("a deep link without the secret counts")
	}
}

func TestDeviceProbeMatchesBase64SecretInSetClipboard(t *testing.T) {
	secret := "synthetic-clip-secret-55"
	config, err := withRuntimeSecretValueOverlay(&RedactionConfig{}, []string{secret}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// mobile: setClipboard takes its content as base64.
	content := base64.StdEncoding.EncodeToString([]byte(secret))
	if !config.ContainsPlatformSecretValue(content) {
		t.Fatal("a base64 secret in setClipboard content was not found")
	}
}

// slowEvidenceProtocol spends its whole finish deadline pulling evidence and
// notes how much time its teardown was given.
type slowEvidenceProtocol struct {
	deviceArtifactProtocol
	teardownLeft time.Duration
}

func (p *slowEvidenceProtocol) FinishDeviceArtifacts(ctx context.Context) {
	<-ctx.Done()
}

func (p *slowEvidenceProtocol) Teardown(ctx context.Context) error {
	deadline, _ := ctx.Deadline()
	p.teardownLeft = time.Until(deadline)
	return ctx.Err()
}

// A branch's evidence that runs out its deadline leaves the teardown a
// fresh one and never fails the branch.
func TestBranchEvidenceDoesNotEatTheTeardownDeadline(t *testing.T) {
	previous := branchEvidenceTimeout
	branchEvidenceTimeout = 20 * time.Millisecond
	t.Cleanup(func() { branchEvidenceTimeout = previous })
	proto := &slowEvidenceProtocol{}
	branch := &VUser{ID: 8, Proto: proto, ResultSink: &deviceArtifactSink{}, RedactionConfig: &RedactionConfig{}}
	if err := branch.closeBranchProtocol(context.Background(), proto); err != nil {
		t.Fatalf("the branch's teardown failed after its evidence ran long: %v", err)
	}
	if proto.teardownLeft < branchTeardownTimeout-time.Second {
		t.Fatalf("the teardown was left %v", proto.teardownLeft)
	}
}

// failingDeviceSink keeps nothing.
type failingDeviceSink struct {
	deviceArtifactSink
}

func (s *failingDeviceSink) RecordDeviceArtifact(artifact protocol.DeviceArtifact) error {
	if artifact.OmittedReason != "" {
		return s.deviceArtifactSink.RecordDeviceArtifact(artifact)
	}
	return errors.New("the archive is closed")
}

// An artifact the run cannot keep gives its bytes back to the virtual
// user's budget; one dropped because its text cannot be scrubbed is
// counted handoff_failed, with no text at all.
func TestDroppedHandoffRefundsAndCounts(t *testing.T) {
	scratch := func() string {
		path := filepath.Join(t.TempDir(), "video")
		if err := os.WriteFile(path, []byte("\x00\x00\x00\x10ftypisom"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	recording := strings.Repeat("a", 32)
	sink := &failingDeviceSink{}
	vu := &VUser{ID: 9, Group: "Mobile", Proto: &deviceArtifactProtocol{}, ResultSink: sink, RedactionConfig: &RedactionConfig{}}
	vu.bindRuntimeTextRedactor()
	share := vu.deviceEvidenceShare()
	share.Use(12)
	handoff := vu.deviceArtifactHandoff(sink)
	handoff([]protocol.DeviceArtifact{{Kind: protocol.ArtifactDeviceVideo, Path: scratch(), Recording: recording, Sequence: 1, Bytes: 12}})
	if share.Remaining() != protocol.MaxDeviceEvidenceRunBytes {
		t.Fatalf("a refused artifact kept its bytes: %d left", share.Remaining())
	}

	kept := &deviceArtifactSink{}
	blocked := &VUser{ID: 10, Group: "Mobile", Proto: &deviceArtifactProtocol{}, ResultSink: kept, RedactionConfig: &RedactionConfig{}}
	blocked.runtimeRedaction.Store(unavailableRuntimePublicationConfig)
	blocked.deviceEvidenceShare().Use(12)
	blocked.deviceArtifactHandoff(kept)([]protocol.DeviceArtifact{{Kind: protocol.ArtifactDeviceVideo, Path: scratch(), Recording: recording, Sequence: 1, Bytes: 12,
		Index: []protocol.DeviceVideoIndexEntry{{Step: 1, Action: "Open"}}, Session: map[string]any{"provider": "generic"}}})
	if len(kept.artifacts) != 1 || kept.artifacts[0].OmittedReason != protocol.DeviceEvidenceOmittedHandoff || kept.artifacts[0].Session != nil || kept.artifacts[0].Index != nil || kept.artifacts[0].Path != "" {
		t.Fatalf("recorded %+v", kept.artifacts)
	}
	if blocked.deviceEvidenceShare().Remaining() != protocol.MaxDeviceEvidenceRunBytes {
		t.Fatal("a dropped artifact kept its bytes")
	}
}

// An artifact whose session record cannot be published still tells the
// archive that pixels were kept under the opt-in after a secret: the
// reason code, never the record's text, rides on the omission.
func TestStrippedHandoffKeepsThePixelOptInUse(t *testing.T) {
	recording := strings.Repeat("c", 32)
	kept := &deviceArtifactSink{}
	blocked := &VUser{ID: 13, Group: "Mobile", Proto: &deviceArtifactProtocol{}, ResultSink: kept, RedactionConfig: &RedactionConfig{}}
	blocked.runtimeRedaction.Store(unavailableRuntimePublicationConfig)
	blocked.deviceArtifactHandoff(kept)([]protocol.DeviceArtifact{
		{Kind: protocol.ArtifactDeviceScreenshot, Recording: recording, OmittedReason: protocol.DeviceEvidenceOmittedTooLarge,
			Session: map[string]any{"provider": "generic", "device_label": "Pixel customer-42", "pixels_opt_in": true, "pixels_kept_despite": protocol.DevicePixelsWithheldSecret}},
		{Kind: protocol.ArtifactDeviceScreenshot, Recording: recording, OmittedReason: protocol.DeviceEvidenceOmittedTooLarge,
			Session: map[string]any{"provider": "generic", "pixels_opt_in": true, "pixels_kept_despite": "customer-42"}},
		{Kind: protocol.ArtifactDeviceScreenshot, Recording: recording, OmittedReason: protocol.DeviceEvidenceOmittedTooLarge,
			Session: map[string]any{"provider": "generic", "pixels_opt_in": true}},
	})
	if len(kept.artifacts) != 3 || kept.artifacts[0].Session != nil {
		t.Fatalf("recorded %+v", kept.artifacts)
	}
	for i, want := range []string{protocol.DevicePixelsWithheldSecret, "", ""} {
		if got := kept.artifacts[i].PixelsKeptAfterSecret; got != want {
			t.Errorf("artifact %d carried %q, want %q", i, got, want)
		}
	}
}

// refusingDeviceSink refuses each artifact with the archive's typed
// omission error for reason.
type refusingDeviceSink struct {
	deviceArtifactSink
	reason string
}

func (s *refusingDeviceSink) RecordDeviceArtifact(artifact protocol.DeviceArtifact) error {
	return &protocol.DeviceEvidenceOmissionError{Reason: s.reason}
}

// A per-artifact refusal (too large, a duplicate, the archive's room for
// optional evidence) gives the bytes back; a run-wide one (the run's
// artifact or byte limit, no archive) or a session_limit one (the archive
// lists no more sessions, so none of the virtual user's renewals could be
// listed either) spends the virtual user's budget, so it stops recording
// video and screenshots.
func TestRunWideRefusalStopsTheVUsersRecording(t *testing.T) {
	cases := []struct {
		reason  string
		runWide bool
	}{
		{protocol.DeviceEvidenceOmittedTooLarge, false},
		{protocol.DeviceEvidenceOmittedDuplicate, false},
		{protocol.DeviceEvidenceOmittedArchiveQuota, false},
		{protocol.DeviceEvidenceOmittedRunBytes, true},
		{protocol.DeviceEvidenceOmittedArtifactLimit, true},
		{protocol.DeviceEvidenceOmittedNoArchive, true},
		{protocol.DeviceEvidenceOmittedSessionLimit, true},
	}
	for _, tc := range cases {
		t.Run(tc.reason, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "video")
			if err := os.WriteFile(path, []byte("\x00\x00\x00\x10ftypisom"), 0o600); err != nil {
				t.Fatal(err)
			}
			sink := &refusingDeviceSink{reason: tc.reason}
			vu := &VUser{ID: 11, Group: "Mobile", Proto: &deviceArtifactProtocol{}, ResultSink: sink, RedactionConfig: &RedactionConfig{}}
			vu.bindRuntimeTextRedactor()
			share := vu.deviceEvidenceShare()
			share.Use(12)
			vu.deviceArtifactHandoff(sink)([]protocol.DeviceArtifact{{Kind: protocol.ArtifactDeviceVideo, Path: path, Recording: strings.Repeat("b", 32), Sequence: 1, Bytes: 12}})
			if tc.runWide && (share.Remaining() != 0 || share.Use(1)) {
				t.Fatalf("a run-wide refusal left %d bytes to record", share.Remaining())
			}
			if !tc.runWide && share.Remaining() != protocol.MaxDeviceEvidenceRunBytes {
				t.Fatalf("a per-artifact refusal kept its bytes: %d left", share.Remaining())
			}
		})
	}
}

// roomDeviceSink keeps an artifact only when the archive's room for
// optional evidence still holds it, refusing it archive_quota otherwise.
type roomDeviceSink struct {
	deviceArtifactSink
	room int64
}

func (s *roomDeviceSink) RecordDeviceArtifact(artifact protocol.DeviceArtifact) error {
	if artifact.OmittedReason == "" && artifact.Bytes > s.room {
		return &protocol.DeviceEvidenceOmissionError{Reason: protocol.DeviceEvidenceOmittedArchiveQuota}
	}
	s.room -= artifact.Bytes
	return s.deviceArtifactSink.RecordDeviceArtifact(artifact)
}

// A segment the archive's optional room cannot hold gives its bytes back,
// and stops the virtual user's video for good (every later segment would
// be refused too); its screenshots go on, and a later, smaller one is
// still kept (card edge case E3).
func TestArchiveQuotaRefusalKeepsLaterSmallerArtifacts(t *testing.T) {
	scratch := func(size int) string {
		path := filepath.Join(t.TempDir(), "artifact")
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	sink := &roomDeviceSink{room: 20}
	vu := &VUser{ID: 12, Group: "Mobile", Proto: &deviceArtifactProtocol{}, ResultSink: sink, RedactionConfig: &RedactionConfig{}}
	vu.bindRuntimeTextRedactor()
	share := vu.deviceEvidenceShare()
	recording := strings.Repeat("d", 32)
	handoff := vu.deviceArtifactHandoff(sink)
	share.Use(30)
	handoff([]protocol.DeviceArtifact{{Kind: protocol.ArtifactDeviceVideo, Path: scratch(30), Recording: recording, Sequence: 1, Bytes: 30}})
	if share.Remaining() != protocol.MaxDeviceEvidenceRunBytes {
		t.Fatalf("an archive_quota refusal did not give its bytes back: %d left", share.Remaining())
	}
	if !share.VideoStopped() {
		t.Fatal("the virtual user's video went on after the archive's room refused a segment")
	}
	if !share.Use(10) {
		t.Fatal("the virtual user stopped taking screenshots after an archive_quota refusal of a segment")
	}
	handoff([]protocol.DeviceArtifact{{Kind: protocol.ArtifactDeviceScreenshot, Path: scratch(10), Recording: recording, Sequence: 1, Bytes: 10}})
	if len(sink.artifacts) != 1 || sink.artifacts[0].Kind != protocol.ArtifactDeviceScreenshot {
		t.Fatalf("the later, smaller artifact was not kept: %+v", sink.artifacts)
	}
	if share.Remaining() != protocol.MaxDeviceEvidenceRunBytes-10 {
		t.Fatalf("the kept artifact's bytes were not spent: %d left", share.Remaining())
	}
}

// A screenshot the archive's optional room refused stops nothing: the
// virtual user's video goes on, and its bytes come back.
func TestArchiveQuotaScreenshotRefusalKeepsTheVideo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shot")
	if err := os.WriteFile(path, make([]byte, 30), 0o600); err != nil {
		t.Fatal(err)
	}
	sink := &roomDeviceSink{room: 20}
	vu := &VUser{ID: 14, Group: "Mobile", Proto: &deviceArtifactProtocol{}, ResultSink: sink, RedactionConfig: &RedactionConfig{}}
	vu.bindRuntimeTextRedactor()
	share := vu.deviceEvidenceShare()
	share.Use(30)
	vu.deviceArtifactHandoff(sink)([]protocol.DeviceArtifact{{Kind: protocol.ArtifactDeviceScreenshot, Path: path, Recording: strings.Repeat("e", 32), Sequence: 1, Bytes: 30}})
	if share.VideoStopped() || share.Remaining() != protocol.MaxDeviceEvidenceRunBytes {
		t.Fatalf("a refused screenshot stopped the video (%t) or kept its bytes (%d left)", share.VideoStopped(), share.Remaining())
	}
}

// The probe matches a secret's raw spelling at any length, as the
// redactor does, but none of its encoded spellings shorter than the
// derived-value minimum; it derives each secret's spellings once.
func TestDeviceProbeVariantsCachedAndBounded(t *testing.T) {
	short := "q7"
	config, err := withRuntimeSecretValueOverlay(&RedactionConfig{}, []string{short, "synthetic-long-pin-81"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cache := newDeviceSecretVariantCache()
	if !config.containsPlatformSecretValue("code q7 typed", cache) {
		t.Fatal("a short secret's raw spelling was not matched")
	}
	encoded := base64.RawStdEncoding.EncodeToString([]byte(short))
	if config.containsPlatformSecretValue("token "+encoded+" in a value", cache) && !strings.Contains("token "+encoded+" in a value", short) {
		t.Fatalf("a short secret's encoded spelling %q was matched", encoded)
	}
	if !config.containsPlatformSecretValue(url.QueryEscape("synthetic-long-pin-81 ")+"x", cache) {
		t.Fatal("a long secret's escaped spelling was not matched")
	}
	cache.mu.Lock()
	cached := len(cache.variants)
	cache.mu.Unlock()
	if cached != 2 {
		t.Fatalf("%d secrets' spellings cached", cached)
	}
	for _, variant := range deviceProbeVariants(short, cache) {
		if len(variant) < minDerivedRuntimeSecretBytes {
			t.Fatalf("a short encoded spelling %q is matched", variant)
		}
	}
	// A secret past 64 KiB is never cached; the cache stays within its
	// byte bound.
	huge := strings.Repeat("h", maxDeviceSecretVariantCachedSecretBytes+1)
	if len(deviceProbeVariants(huge, cache)) == 0 {
		t.Fatal("a large secret has no spellings")
	}
	cache.mu.Lock()
	_, kept := cache.variants[huge]
	cache.mu.Unlock()
	if kept {
		t.Fatal("a secret past 64 KiB was cached")
	}
	full := newDeviceSecretVariantCache()
	for i := 0; full.bytes < maxDeviceSecretVariantCacheBytes-maxDeviceSecretVariantCachedSecretBytes*8; i++ {
		deviceProbeVariants(fmt.Sprintf("%d-%s", i, strings.Repeat("s", 60<<10)), full)
	}
	deviceProbeVariants("one-more-synthetic-secret", full)
	deviceProbeVariants(strings.Repeat("t", 60<<10), full)
	if full.bytes > maxDeviceSecretVariantCacheBytes {
		t.Fatalf("the cache holds %d bytes", full.bytes)
	}
}

// The run's hard stop cuts a branch's evidence short at once; its session
// is still closed under a fresh deadline.
func TestHardStopCutsBranchEvidence(t *testing.T) {
	hardStop, stop := context.WithCancel(context.Background())
	stop()
	proto := &slowEvidenceProtocol{}
	branch := &VUser{ID: 9, Proto: proto, ResultSink: &deviceArtifactSink{}, RedactionConfig: &RedactionConfig{}, HardStopCtx: hardStop, RunHardStopCtx: hardStop}
	started := time.Now()
	if err := branch.closeBranchProtocol(hardStop, proto); err != nil {
		t.Fatalf("the branch's teardown failed after a hard stop: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("a hard stop waited %v for the evidence", elapsed)
	}
	if proto.teardownLeft < branchTeardownTimeout-time.Second {
		t.Fatalf("the teardown was left %v", proto.teardownLeft)
	}
	// A shed virtual user (its HardStopCtx cancelled, the run's not) keeps
	// the bound.
	shed, shedStop := context.WithCancel(context.Background())
	shedStop()
	ctx, cancel := (&VUser{HardStopCtx: shed, RunHardStopCtx: context.Background()}).deviceEvidenceContext(time.Hour)
	defer cancel()
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < 59*time.Minute || ctx.Err() != nil {
		t.Fatal("an evidence context without a hard stop lost its bound")
	}
}
