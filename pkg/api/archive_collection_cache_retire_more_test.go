package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// When the copy retired last is an uncollected replaced source's (here the
// replaced target sorts after every other), the intent's now-empty token and
// test directories are removed too, so later passes do not rediscover them.
// (Review round 6.)
func TestEmptyCollectionDirectoriesGoWithTheLastRetiredCopy(t *testing.T) {
	tr, sqlite, run, backend := collectionCacheFixture(t, "gen-1", "gen-spare", "gen-z")
	root := os.Getenv("APEXLOAD_ARCHIVE_DIR")
	run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-z": run.remoteClientsByTarget["gen-z"]}
	delete(run.remoteClientsByTarget, "gen-z")
	run.remoteTargetStates = map[string]string{"gen-z": remoteTargetStateEvacuated}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-spare", VUsers: 1}}
	spare := run.remoteClientsByTarget["gen-spare"]
	run.remoteClientsByTarget["gen-spare"] = nil
	if _, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err == nil {
		t.Fatal("attempt 1 succeeded without gen-spare")
	}
	intent, err := sqlite.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	copyDir := cachedCopyDir(root, run, intent.IntentToken, "gen-z")
	anchor, ok := intent.CachedSources["gen-z"]
	if !ok || !dirExists(copyDir) {
		t.Fatalf("gen-z not cached: %v", intent.CachedSources)
	}
	// The final attempt drops gen-z: its copy no longer loads and it is gone.
	if err := os.WriteFile(filepath.Join(copyDir, anchor.ReceiptSHA256, "transactions.jsonl"), []byte("damaged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run.remoteArchiveClientsByTarget["gen-z"] = &deadGeneratorArchiveClient{}
	run.remoteClientsByTarget["gen-spare"] = spare
	ended := time.Now().UTC()
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", ended, true)
	if err != nil || record == nil {
		t.Fatalf("final attempt = %v", err)
	}
	if _, err := sqlite.UpdateTestStatusIfActive(run.ID, "COMPLETE", &ended, ""); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	if err := tr.retirePublishedCollectionCaches(context.Background()); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	testDir := filepath.Join(root, "_collection", run.ID)
	if dirExists(filepath.Join(testDir, intent.IntentToken)) || dirExists(testDir) {
		entries, _ := os.ReadDir(filepath.Join(testDir, intent.IntentToken))
		t.Fatalf("empty collection directories left behind (%d entries): %s", len(entries), testDir)
	}
}

// A root that keeps only a copy the published archive did not collect (a
// required source of a tolerated-loss run, not a replaced one) reads the
// published manifest but never re-validates the whole archive: a damaged
// published artifact makes no later pass fail. (Review round 6.)
func TestKeptUncollectedCopyCausesNoRevalidation(t *testing.T) {
	tr, sqlite, run, backend := collectionCacheFixture(t, "gen-1", "gen-2")
	rootA := os.Getenv("APEXLOAD_ARCHIVE_DIR")
	gen2 := run.remoteClientsByTarget["gen-2"]
	run.remoteClientsByTarget["gen-2"] = nil
	if _, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err == nil {
		t.Fatal("attempt 1 succeeded without gen-2")
	}
	intent, err := sqlite.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	copyA := cachedCopyDir(rootA, run, intent.IntentToken, "gen-1")
	if !dirExists(copyA) {
		t.Fatal("gen-1 not cached on A")
	}
	// Controller B, own root: gen-1 is gone; the collection does not require
	// every source.
	rootB := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", rootB)
	run.remoteClientsByTarget["gen-1"] = &deadGeneratorArchiveClient{}
	run.remoteClientsByTarget["gen-2"] = gen2
	ended := time.Now().UTC()
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", ended, false)
	if err != nil || record == nil {
		t.Fatalf("attempt on B = %v", err)
	}
	if _, err := sqlite.UpdateTestStatusIfActive(run.ID, "COMPLETE", &ended, ""); err != nil {
		t.Fatal(err)
	}
	resolve := func(p string) string { r, _ := filepath.EvalSymlinks(p); return r }
	realA, realB := resolve(rootA), resolve(rootB)
	if err := os.CopyFS(filepath.Join(realA, "remote", run.ID), os.DirFS(filepath.Join(realB, "remote", run.ID))); err != nil {
		t.Fatal(err)
	}
	for _, field := range []*string{&record.ArchivePath, &record.ManifestPath, &record.ArchiveURI, &record.ManifestURI} {
		*field = strings.Replace(strings.Replace(*field, realB, realA, 1), rootB, rootA, 1)
	}
	if err := sqlite.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", rootA)
	for pass := 1; pass <= 2; pass++ {
		if err := tr.retirePublishedCollectionCaches(context.Background()); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
	}
	if !dirExists(copyA) {
		t.Fatal("the kept copy was removed")
	}
	manifest, err := loadRunArchiveManifest(record.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(filepath.Dir(record.ManifestPath), manifest.Artifacts[0].Name)
	if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tr.retirePublishedCollectionCaches(context.Background()); err != nil {
		t.Fatalf("a pass that can retire nothing re-validated the whole published archive: %v", err)
	}
}

// A generator evacuated at t1 and reused at t2 ran nothing between them: that
// gap is not required, while its reused share is. (Review round 6.)
func TestReuseGapIsNotRequired(t *testing.T) {
	base := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	t0, t1, t2, end := base, base.Add(2*time.Minute), base.Add(6*time.Minute), base.Add(10*time.Minute)
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	setup := func() *telemetrySourceLedger {
		run := &ManagedTest{ID: "reuse-gap"}
		ledger := telemetrySourceLedgerLocked(run)
		ledger.assign("gen-1", t0)
		ledger.assign("gen-2", t0)
		ledger.retireEvacuated("gen-2", t1) // evacuated; gen-3 replaces it
		ledger.assign("gen-3", t1)
		ledger.retireEvacuated("gen-3", t2) // gen-3 evacuated; gen-2 reused
		ledger.assign("gen-2", t2)
		return ledger
	}
	measure := func(ledger *telemetrySourceLedger, observed map[string]*coverageSpans) TelemetryCoverage {
		_, requirements, _ := ledger.coverageSnapshot()
		coverage, _ := telemetryCoverageOver(observed, requiredTelemetrySources(observed, requirements, nil, t0, end), false, t0, end)
		return coverage
	}
	full := map[string]*coverageSpans{
		"gen-1": {spans: [][2]int64{{ms(t0), ms(end)}}},
		"gen-2": {spans: [][2]int64{{ms(t0), ms(t1)}, {ms(t2), ms(end)}}},
		"gen-3": {spans: [][2]int64{{ms(t1), ms(t2)}}},
	}
	if coverage := measure(setup(), full); coverage.UnknownMs != 0 {
		t.Fatalf("every moment had all its participants observed, yet %d ms are unknown", coverage.UnknownMs)
	}
	// The reused share is required: gen-2 observed for only one minute after
	// its reuse leaves the rest of the run unknown.
	partial := map[string]*coverageSpans{
		"gen-1": full["gen-1"],
		"gen-2": {spans: [][2]int64{{ms(t0), ms(t1)}, {ms(t2), ms(t2.Add(time.Minute))}}},
		"gen-3": full["gen-3"],
	}
	coverage := measure(setup(), partial)
	if want := ms(end) - ms(t2.Add(time.Minute)); coverage.UnknownMs != want {
		t.Fatalf("unknown = %d ms, want %d (the unobserved part of the reused share)", coverage.UnknownMs, want)
	}
	for _, source := range coverage.Sources {
		if source.Source == "gen-2" && source.RequiredMs != (ms(t1)-ms(t0))+(ms(end)-ms(t2)) {
			t.Fatalf("gen-2 required %d ms, want its two shares only", source.RequiredMs)
		}
	}
}

// The checkpoint carries a reuse gap; one written before the field decodes
// as a single interval; an invalid gap list is refused.
func TestTelemetryCheckpointKeepsReuseGaps(t *testing.T) {
	run := &ManagedTest{ID: "reuse-gap-checkpoint", executionGeneration: 3, initialArchiveProvenance: &RunArchiveProvenance{RunIncarnation: "incarnation-1"}}
	ledger := telemetrySourceLedgerLocked(run)
	base := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	ledger.assign("gen-2", base)
	ledger.retireEvacuated("gen-2", base.Add(2*time.Minute))
	ledger.assign("gen-2", base.Add(6*time.Minute))
	cp := captureTelemetryCheckpointLocked(run)
	wantGap := [][2]int64{{base.Add(2 * time.Minute).UnixMilli(), base.Add(6 * time.Minute).UnixMilli()}}
	if !reflect.DeepEqual(cp.RequirementGaps["gen-2"], wantGap) {
		t.Fatalf("captured gaps = %v, want %v", cp.RequirementGaps, wantGap)
	}
	decode := func(t *testing.T, cp telemetryCheckpoint) (*telemetrySourceLedger, error) {
		t.Helper()
		raw, err := json.Marshal(cp)
		if err != nil {
			t.Fatal(err)
		}
		restored, _, err := decodeTelemetryCheckpoint(string(raw), cp.Revision, run, 0)
		return restored, err
	}
	restored, err := decode(t, cp)
	if err != nil {
		t.Fatal(err)
	}
	if _, requirements, _ := restored.coverageSnapshot(); !reflect.DeepEqual(requirements["gen-2"].gaps, wantGap) {
		t.Fatalf("restored gaps = %v, want %v", requirements["gen-2"].gaps, wantGap)
	}
	older := cp
	older.RequirementGaps = nil
	if restored, err = decode(t, older); err != nil {
		t.Fatal(err)
	}
	if _, requirements, _ := restored.coverageSnapshot(); len(requirements["gen-2"].gaps) != 0 {
		t.Fatalf("a checkpoint without the field restored gaps %v", requirements["gen-2"].gaps)
	}
	// Unsorted or overlapping gaps (a clock step) are normalised, not refused.
	unsorted := cp
	unsorted.RequirementGaps = map[string][][2]int64{"gen-2": {{50, 60}, {10, 30}, {20, 40}}}
	if restored, err = decode(t, unsorted); err != nil {
		t.Fatalf("unsorted, overlapping gaps refused: %v", err)
	}
	if _, requirements, _ := restored.coverageSnapshot(); !reflect.DeepEqual(requirements["gen-2"].gaps, [][2]int64{{10, 40}, {50, 60}}) {
		t.Fatalf("normalised gaps = %v", requirements["gen-2"].gaps)
	}
	for name, gaps := range map[string]map[string][][2]int64{
		"unknown source": {"gen-9": wantGap},
		"empty span":     {"gen-2": {{10, 10}}},
		"negative span":  {"gen-2": {{40, 20}}},
		"before epoch":   {"gen-2": {{-10, 20}}},
		"no gaps":        {"gen-2": {}},
	} {
		invalid := cp
		invalid.RequirementGaps = gaps
		if _, err := decode(t, invalid); err == nil {
			t.Fatalf("%s: gaps %v accepted", name, gaps)
		}
	}
}
