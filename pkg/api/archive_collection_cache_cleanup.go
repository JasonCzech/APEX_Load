package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type collectionCacheCleanupCandidate struct {
	testID, token string
	identity      os.FileInfo
	// archiveRoot is the archive root the candidate was found under when it is
	// not this controller's own slot root (a vacant worker slot's root the
	// primary cleans); empty for the own root.
	archiveRoot string
}

// cleanupArchiveRoot is the archive root whose locks guard the candidate.
func (tr *TestRunner) cleanupArchiveRoot(candidate collectionCacheCleanupCandidate) string {
	if candidate.archiveRoot != "" {
		return candidate.archiveRoot
	}
	return tr.runnerArchiveRoot()
}

// File-lock acquisition checks the actual deadline even before a context timer
// publishes Err. Cleanup must use that same authority boundary when deciding
// whether a busy-source timeout belongs to its own retry window or its caller.
func collectionCacheCleanupContextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !deadline.After(time.Now()) {
		return context.DeadlineExceeded
	}
	return nil
}

// Discover local copies, not global SQL jobs: controllers may use independent
// staging roots. SQL anchors remain available to every controller until normal
// test retention removes them. A local copy of an expected source that no
// anchor names is pruned (pruneUnanchoredCollectionTargets); once a resolved
// intent's publication is confirmed, every copy the archive collected and
// every replaced source's copy is retired (another source's uncollected copy
// is kept); and the directory of a collection whose test is gone, or whose
// test's current intent has another token, is reclaimed
// (reclaimOrphanCollectionCache).
func discoverCollectionCacheCleanupCandidates(ctx context.Context, root *os.Root) ([]collectionCacheCleanupCandidate, error) {
	// Match the physical-admission entry bound so a valid admitted cache cannot
	// strand later candidates behind a smaller discovery limit.
	remaining := 100000
	var candidates []collectionCacheCleanupCandidate
	var walk func(*os.Root, string) error
	walk = func(parent *os.Root, testID string) error {
		dir, err := parent.Open(".")
		if err != nil {
			return err
		}
		defer dir.Close()
		for {
			if err := collectionCacheCleanupContextError(ctx); err != nil {
				return err
			}
			entries, readErr := dir.ReadDir(128)
			for _, entry := range entries {
				remaining--
				if remaining < 0 {
					return errors.New("collection cache cleanup scan limit exceeded")
				}
				if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
					continue
				}
				if testID == "" {
					if validateArchiveRunID(entry.Name()) != nil {
						continue
					}
				} else if validateArchiveIntentToken(entry.Name()) != nil {
					continue
				}
				child, err := openArchiveChildDirectoryAt(parent, entry.Name(), false, 0)
				if err != nil {
					return err
				}
				if testID == "" {
					err = walk(child, entry.Name())
				} else {
					info, statErr := child.Stat(".")
					err = statErr
					if err == nil {
						candidates = append(candidates, collectionCacheCleanupCandidate{testID: testID, token: entry.Name(), identity: info})
					}
				}
				_ = child.Close()
				if err != nil {
					return err
				}
			}
			if readErr == io.EOF {
				return nil
			}
			if readErr != nil {
				return readErr
			}
		}
	}
	err := walk(root, "")
	return candidates, err
}

func (tr *TestRunner) retirePublishedCollectionCaches(ctx context.Context) error {
	if tr == nil || tr.archiveCollectionStore() == nil || tr.archiveStore == nil || tr.testStore == nil {
		return nil
	}
	if tr.leadership != nil && !tr.isExecutionLeader() {
		return nil
	}
	failures := []error{tr.retirePublishedCollectionCachesInRoot(ctx, tr.runnerArchiveRoot(), "")}
	// With scale-out the primary also cleans the roots of worker slots with no
	// live holder, as source retention does: with shared archive staging it
	// collects the runs it adopts from a worker slot there
	// (archiveCollectionRoot), and a slot that is never held again would
	// otherwise keep their copies, and its dead worker's, for good. A slot's
	// holder cleans its own root.
	if tr.scaleOutEnabled && tr.runnerExecutionSlot() == 0 {
		for _, slotRoot := range tr.vacantWorkerSlotArchiveRoots() {
			if err := collectionCacheCleanupContextError(ctx); err != nil {
				return errors.Join(append(failures, err)...)
			}
			failures = append(failures, tr.retirePublishedCollectionCachesInRoot(ctx, slotRoot, slotRoot))
		}
	}
	return errors.Join(failures...)
}

// retirePublishedCollectionCachesInRoot runs one cleanup pass over the
// collection cache of archiveRoot. verdictRoot names the root in the kept
// verdicts and the candidates: empty for this controller's own slot root,
// archiveRoot itself for another root.
func (tr *TestRunner) retirePublishedCollectionCachesInRoot(ctx context.Context, archiveRootPath, verdictRoot string) error {
	path, err := resolveArchiveDirectoryRoot(archiveRootPath, false)
	if os.IsNotExist(err) {
		tr.forgetGoneCollectionCacheVerdicts(verdictRoot, nil)
		return nil
	}
	if err != nil {
		return err
	}
	archiveRoot, err := openArchiveDirectoryNoSymlink(path)
	if err != nil {
		return err
	}
	defer archiveRoot.Close()
	root, err := openArchiveChildDirectoryAt(archiveRoot, "_collection", false, 0)
	if os.IsNotExist(err) {
		tr.forgetGoneCollectionCacheVerdicts(verdictRoot, nil)
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	// Whoever removed a collection's directory during or before this pass
	// (this pass, another controller sharing the root, an operator), its
	// remembered verdict goes too.
	defer tr.forgetGoneCollectionCacheVerdicts(verdictRoot, root)
	candidates, scanErr := discoverCollectionCacheCleanupCandidates(ctx, root)
	failures := []error{scanErr}
	for _, candidate := range candidates {
		if err := collectionCacheCleanupContextError(ctx); err != nil {
			return errors.Join(append(failures, err)...)
		}
		candidate.archiveRoot = verdictRoot
		if err := tr.retirePublishedCollectionCache(ctx, root, candidate); err != nil {
			failures = append(failures, fmt.Errorf("collection cache %s: %w", candidate.testID, err))
		}
	}
	return errors.Join(failures...)
}

func (tr *TestRunner) retirePublishedCollectionCache(ctx context.Context, root *os.Root, candidate collectionCacheCleanupCandidate) error {
	intent, err := tr.archiveCollectionStore().GetRunArchiveCollection(candidate.testID)
	if errors.Is(err, sql.ErrNoRows) {
		// Reclaimed only when the test itself is gone (its intent went with
		// it); a test row that no longer matches the intent's run identity
		// keeps its copies, so a stale identity never grants deletion.
		return tr.reclaimOrphanCollectionCache(ctx, root, candidate)
	}
	if err != nil {
		return err
	}
	// Every current intent, resolved or not, is visited: its unanchored
	// copies on this root are pruned below. Published copies are retired only
	// for a resolved one.
	if intent == nil || intent.IntentToken != candidate.token {
		return tr.reclaimOrphanCollectionCache(ctx, root, candidate)
	}
	archiveRoot := tr.cleanupArchiveRoot(candidate)
	lockCtx, cancel := context.WithTimeout(ctx, time.Second)
	release, err := lockArchivePublicationSourceInRoot(lockCtx, archiveRoot, candidate.testID)
	cancel()
	if errors.Is(err, context.DeadlineExceeded) && collectionCacheCleanupContextError(ctx) == nil {
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	// Reload after waiting: deletion/replacement must not inherit cleanup authority.
	intent, err = tr.archiveCollectionStore().GetRunArchiveCollection(candidate.testID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if intent == nil || intent.IntentToken != candidate.token {
		return nil
	}
	testRoot, err := openArchiveChildDirectoryAt(root, candidate.testID, false, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer testRoot.Close()
	tokenRoot, err := openArchiveChildDirectoryAt(testRoot, candidate.token, false, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer tokenRoot.Close()
	info, err := tokenRoot.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(info, candidate.identity) {
		return errors.New("collection cache directory changed after discovery")
	}
	pruned, err := pruneUnanchoredCollectionTargets(ctx, archiveRoot, tokenRoot, intent)
	if err != nil {
		return err
	}
	if pruned {
		// The prune may have taken the last copy here: the now-empty token
		// and test directories go too, so later passes do not rediscover
		// them; a non-empty one stays.
		if err := tr.removeEmptyCollectionDirectories(ctx, root, candidate); err != nil {
			return err
		}
	}
	if !intent.Resolved || len(intent.CachedSources) == 0 {
		return nil
	}
	cache := &collectionSourceCache{root: root, intent: intent}
	localTargets := make(map[string]bool)
	for target, anchor := range intent.CachedSources {
		parent, err := cache.targetRoot(target, false)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		info, err := parent.Lstat(anchor.ReceiptSHA256)
		_ = parent.Close()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("anchored collection source is not a directory")
		}
		localTargets[target] = true
	}
	if len(localTargets) == 0 {
		return nil
	}
	manifest, err := tr.confirmCollectionCachePublication(ctx, candidate.archiveRoot, intent, localTargets)
	if err != nil {
		return err
	}
	if manifest == nil {
		return nil
	}
	confirmed := make(map[string]bool)
	for _, source := range manifest.SourceCoverage.Sources {
		confirmed[source.Target] = source.Collected
	}
	targets := make([]string, 0, len(intent.CachedSources))
	for target := range intent.CachedSources {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	for _, target := range targets {
		if !localTargets[target] {
			continue
		}
		if err := collectionCacheCleanupContextError(ctx); err != nil {
			return err
		}
		if !confirmed[target] {
			// Anchored but not collected by the published archive. A replaced
			// source's copy (dropped by its deadline, its slot or a failed
			// load) is never read again and is removed. Any other source's
			// copy may hold evidence the archive lacks and is kept.
			if slices.Contains(intent.ReplacedSources, target) {
				if err := removeUncollectedCollectionCopy(ctx, archiveRoot, tokenRoot, target, intent.CachedSources[target]); err != nil {
					return err
				}
			}
			continue
		}
		source, err := cache.load(ctx, target)
		if err != nil {
			return err
		}
		if source == nil {
			continue
		}
		identity, err := source.root.Stat(".")
		if err == nil {
			err = verifyCollectionCacheForCleanup(ctx, source)
		}
		source.close()
		if err != nil {
			return err
		}
		relative := filepath.Join(candidate.testID, candidate.token, sha256BytesHex([]byte(target)), intent.CachedSources[target].ReceiptSHA256)
		unlock, err := lockArchiveNamespaceInRoot(ctx, archiveRoot, "_collection_locks", "capacity.lock")
		if err != nil {
			return err
		}
		err = collectionCacheCleanupContextError(ctx)
		if err == nil {
			err = removeArchiveDirectoryAt(root, relative, identity)
		}
		if err == nil { // Only empty parents may disappear; unanchored siblings remain.
			_ = root.Remove(filepath.Dir(relative))
			_ = root.Remove(filepath.Join(candidate.testID, candidate.token))
			_ = root.Remove(candidate.testID)
		}
		unlock()
		if err != nil {
			return err
		}
	}
	// Whatever was retired last, the intent's now-empty directories go too,
	// so a later pass does not rediscover them; a non-empty one stays.
	return tr.removeEmptyCollectionDirectories(ctx, root, candidate)
}

// removeEmptyCollectionDirectories removes the candidate's token directory and
// then its test directory, each only when empty, under the cache capacity
// lock.
func (tr *TestRunner) removeEmptyCollectionDirectories(ctx context.Context, root *os.Root, candidate collectionCacheCleanupCandidate) error {
	unlock, err := lockArchiveNamespaceInRoot(ctx, tr.cleanupArchiveRoot(candidate), "_collection_locks", "capacity.lock")
	if err != nil {
		return err
	}
	defer unlock()
	_ = root.Remove(filepath.Join(candidate.testID, candidate.token))
	_ = root.Remove(candidate.testID)
	return nil
}

// removeUncollectedCollectionCopy removes this root's copies of target, an
// anchored source the confirmed publication did not collect, under the cache
// capacity lock. The caller holds the run's publication source lock.
func removeUncollectedCollectionCopy(ctx context.Context, archiveRoot string, tokenRoot *os.Root, target string, anchor storage.RunArchiveCollectionSource) error {
	name := sha256BytesHex([]byte(target))
	info, err := tokenRoot.Lstat(filepath.Join(name, anchor.ReceiptSHA256))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("anchored collection source is not a directory")
	}
	unlock, err := lockArchiveNamespaceInRoot(ctx, archiveRoot, "_collection_locks", "capacity.lock")
	if err != nil {
		return err
	}
	defer unlock()
	if err := collectionCacheCleanupContextError(ctx); err != nil {
		return err
	}
	if err := tokenRoot.RemoveAll(name); err != nil {
		return err
	}
	return syncOpenedArchiveDirectory(tokenRoot)
}

// collectionCacheOrphaned says no collection can read the candidate's
// directory again: its test is gone (deleting a test deletes its intent), or
// the test's current intent carries another token. A test that still exists
// without a matching current intent (its run identity changed) is not
// orphaned here: a mismatched identity never grants deletion.
func (tr *TestRunner) collectionCacheOrphaned(candidate collectionCacheCleanupCandidate) (bool, error) {
	intent, err := tr.archiveCollectionStore().GetRunArchiveCollection(candidate.testID)
	if err == nil {
		return intent != nil && intent.IntentToken != candidate.token, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if _, err := tr.testStore.GetTest(candidate.testID); errors.Is(err, sql.ErrNoRows) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	return false, nil
}

// reclaimOrphanCollectionCache removes this root's cache directory of an
// orphaned collection (collectionCacheOrphaned). It waits for nothing; a run
// whose source lock is busy is left for the next pass.
func (tr *TestRunner) reclaimOrphanCollectionCache(ctx context.Context, root *os.Root, candidate collectionCacheCleanupCandidate) error {
	if orphaned, err := tr.collectionCacheOrphaned(candidate); err != nil || !orphaned {
		return err
	}
	archiveRoot := tr.cleanupArchiveRoot(candidate)
	lockCtx, cancel := context.WithTimeout(ctx, time.Second)
	release, err := lockArchivePublicationSourceInRoot(lockCtx, archiveRoot, candidate.testID)
	cancel()
	if errors.Is(err, context.DeadlineExceeded) && collectionCacheCleanupContextError(ctx) == nil {
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	// Reload after waiting: deletion authority holds only if it still does.
	if orphaned, err := tr.collectionCacheOrphaned(candidate); err != nil || !orphaned {
		return err
	}
	testRoot, err := openArchiveChildDirectoryAt(root, candidate.testID, false, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer testRoot.Close()
	info, err := testRoot.Lstat(candidate.token)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(info, candidate.identity) {
		return errors.New("collection cache directory changed after discovery")
	}
	unlock, err := lockArchiveNamespaceInRoot(ctx, archiveRoot, "_collection_locks", "capacity.lock")
	if err != nil {
		return err
	}
	defer unlock()
	if err := collectionCacheCleanupContextError(ctx); err != nil {
		return err
	}
	if err := testRoot.RemoveAll(candidate.token); err != nil {
		return err
	}
	tr.forgetKeptCollectionCacheVerdicts(candidate.testID, candidate.token)
	if err := syncOpenedArchiveDirectory(testRoot); err != nil {
		return err
	}
	_ = root.Remove(candidate.testID) // only when empty
	return nil
}

// pruneUnanchoredCollectionTargets removes this root's copies of the intent's
// expected sources that no SQL anchor names: an eviction run on another
// controller's root, an eviction whose directory removal failed, a crash
// between an anchor's deletion and its directory's removal, or a save that
// crashed before its anchor. A copy without an anchor is never loaded, so it
// only takes room. The caller holds the run's publication source lock, which
// every save on this root holds for its whole stage, so no save of the same
// run is in progress here; removal also takes the cache capacity lock, so no
// usage walk sees an entry vanish part way.
// It reports whether it removed anything.
func pruneUnanchoredCollectionTargets(ctx context.Context, archiveRoot string, tokenRoot *os.Root, intent *storage.RunArchiveCollectionIntent) (bool, error) {
	anchored := make(map[string]bool, len(intent.CachedSources))
	for target := range intent.CachedSources {
		anchored[sha256BytesHex([]byte(target))] = true
	}
	unanchored := make(map[string]bool)
	for target := range intent.Sources {
		if name := sha256BytesHex([]byte(target)); !anchored[name] {
			unanchored[name] = true
		}
	}
	if len(unanchored) == 0 {
		return false, nil
	}
	dir, err := tokenRoot.Open(".")
	if err != nil {
		return false, err
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		return false, err
	}
	var prune []string
	for _, entry := range entries {
		if entry.IsDir() && entry.Type()&os.ModeSymlink == 0 && unanchored[entry.Name()] {
			prune = append(prune, entry.Name())
		}
	}
	if len(prune) == 0 {
		return false, nil
	}
	unlock, err := lockArchiveNamespaceInRoot(ctx, archiveRoot, "_collection_locks", "capacity.lock")
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := collectionCacheCleanupContextError(ctx); err != nil {
		return false, err
	}
	var failures []error
	for _, name := range prune {
		if err := tokenRoot.RemoveAll(name); err != nil {
			failures = append(failures, err)
		}
	}
	if err := syncOpenedArchiveDirectory(tokenRoot); err != nil {
		failures = append(failures, err)
	}
	return true, errors.Join(failures...)
}

// keptCollectionCacheVerdict is a key of TestRunner.collectionCacheVerdicts:
// a publication whose manifest was read and left nothing retirable on this
// root. A root that only keeps a copy (another source the archive did not
// collect) then reads that manifest once, not every pass. A new publication
// (another manifest digest), another set of local copies or another replaced
// set is read again. The runner keeps at most one verdict per collection
// (a new verdict replaces the old one), and each cleanup pass drops the
// verdict of every collection whose directory is no longer on this root,
// whoever removed it; the verdicts die with the runner. root is empty for this
// controller's own slot root and names any other root a pass covers (a vacant
// worker slot's, on the primary), so one root's pass keeps another's verdicts.
type keptCollectionCacheVerdict struct {
	root, testID, token, manifest, copies string
}

func keptCollectionCacheKey(intent *storage.RunArchiveCollectionIntent, manifestSHA256 string, localTargets map[string]bool) keptCollectionCacheVerdict {
	copies := make([]string, 0, len(localTargets)+len(intent.ReplacedSources)+1)
	for target := range localTargets {
		copies = append(copies, target)
	}
	sort.Strings(copies)
	copies = append(copies, "\x00")
	copies = append(copies, intent.ReplacedSources...)
	return keptCollectionCacheVerdict{testID: intent.TestID, token: intent.IntentToken, manifest: strings.ToLower(manifestSHA256), copies: strings.Join(copies, "\x00")}
}

// forgetKeptCollectionCacheVerdicts drops the remembered verdicts of one
// collection.
func (tr *TestRunner) forgetKeptCollectionCacheVerdicts(testID, token string) {
	tr.collectionCacheVerdicts.Range(func(key, _ any) bool {
		if verdict := key.(keptCollectionCacheVerdict); verdict.testID == testID && verdict.token == token {
			tr.collectionCacheVerdicts.Delete(key)
		}
		return true
	})
}

// forgetGoneCollectionCacheVerdicts drops the verdict of every collection of
// verdictRoot (keptCollectionCacheVerdict.root) whose token directory is no
// longer under root (nil: no cache root at all).
func (tr *TestRunner) forgetGoneCollectionCacheVerdicts(verdictRoot string, root *os.Root) {
	tr.collectionCacheVerdicts.Range(func(key, _ any) bool {
		verdict := key.(keptCollectionCacheVerdict)
		if verdict.root != verdictRoot {
			return true
		}
		if root == nil {
			tr.collectionCacheVerdicts.Delete(key)
		} else if _, err := root.Lstat(filepath.Join(verdict.testID, verdict.token)); errors.Is(err, fs.ErrNotExist) {
			tr.collectionCacheVerdicts.Delete(key)
		}
		return true
	})
}

// collectionCleanupWarning rate-limits the cleanup's warning: a fault is
// logged when it differs from the last one logged, an hour after it, or
// after a clean pass.
type collectionCleanupWarning struct {
	last string
	at   time.Time
}

// shouldLog records one pass's result (nil: a clean pass, never logged) and
// says whether to log it.
func (w *collectionCleanupWarning) shouldLog(err error, now time.Time) bool {
	if err == nil {
		*w = collectionCleanupWarning{}
		return false
	}
	text := err.Error()
	if text == w.last && now.Sub(w.at) < time.Hour {
		return false
	}
	w.last, w.at = text, now
	return true
}

func (tr *TestRunner) confirmCollectionCachePublication(ctx context.Context, verdictRoot string, intent *storage.RunArchiveCollectionIntent, localTargets map[string]bool) (*RunArchiveManifest, error) {
	row, err := tr.testStore.GetTest(intent.TestID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row == nil || row.EndTime == nil || !isTerminalTestStatus(row.Status) || normalizeProjectID(row.ProjectID) != normalizeProjectID(intent.ProjectID) || !archiveRunTimestampMatches(row.StartTime, intent.StartTime, tr.testStore) {
		return nil, nil
	}
	if outbox := tr.archiveFinalizationOutbox(); outbox != nil {
		pending, err := outbox.GetArchiveFinalizationJob(intent.TestID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if pending != nil {
			return nil, nil
		}
	} else {
		return nil, nil
	}
	if cleanup, ok := tr.archiveStore.(archiveCleanupOutbox); ok {
		pending, err := cleanup.GetArchiveCleanupJob(intent.TestID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if pending != nil {
			return nil, nil
		}
	}
	record, err := tr.archiveStore.GetRunArchive(intent.TestID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, nil
	}
	digest, err := hex.DecodeString(record.ManifestSHA256)
	if err != nil || len(digest) != sha256.Size {
		return nil, errors.New("published archive lacks a manifest trust anchor")
	}
	if record.TestID != intent.TestID || !archiveRunTimestampMatches(record.CompletedAt, *row.EndTime, tr.testStore) {
		return nil, errors.New("published archive belongs to another terminal incarnation")
	}
	// This publication was already read and leaves nothing to retire here:
	// do not read its manifest again on every pass.
	verdict := keptCollectionCacheKey(intent, record.ManifestSHA256, localTargets)
	verdict.root = verdictRoot
	if _, kept := tr.collectionCacheVerdicts.Load(verdict); kept {
		return nil, nil
	}
	var data []byte
	var localRoot *os.Root
	if archiveRecordBackend(record) == archiveBackendFilesystem {
		if err := validateArchivePublicationPaths(record); err != nil {
			return nil, err
		}
		localRoot, err = openArchiveDirectoryNoSymlink(record.ArchivePath)
		if err != nil {
			return nil, err
		}
		defer localRoot.Close()
		data, _, err = readArchiveFileAtRootLimitedContext(ctx, localRoot, runArchiveManifestFileName, maxArchiveManifestDownloadBytes)
	} else {
		if err := validatePublishedArchiveSourceRecord(record); err != nil {
			return nil, err
		}
		backend, err := archiveMaterializationRuntime(currentArchiveBackend(), record)
		if err != nil {
			return nil, err
		}
		bucket, err := backend.openBucket(ctx)
		if err != nil {
			return nil, err
		}
		defer bucket.Close()
		remote, readErr := readArchiveObjectLimited(ctx, bucket, backend.objectKey(record.TestID, runArchiveManifestFileName), maxArchiveManifestDownloadBytes)
		if readErr != nil {
			return nil, readErr
		}
		data = remote
	}
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(sha256BytesHex(data), record.ManifestSHA256) {
		return nil, errors.New("published archive commit marker differs from catalog")
	}
	manifest, _, err := decodeMaterializationManifest(record, data)
	if err != nil {
		return nil, err
	}
	if !runArchiveManifestMatchesStoredTest(manifest, row, tr.testStore) || manifest.Status != row.Status || !archiveRunTimestampMatches(archiveManifestRequestedAt(manifest), row.StartTime, tr.testStore) || !archiveRunTimestampMatches(manifest.CompletedAt, *row.EndTime, tr.testStore) {
		return nil, errors.New("published manifest belongs to another terminal outcome")
	}
	if project := strings.TrimSpace(manifest.Provenance.ProjectID); project != "" && normalizeProjectID(project) != normalizeProjectID(intent.ProjectID) {
		return nil, errors.New("published manifest belongs to another project")
	}
	if manifest.SourceCoverage == nil {
		return nil, errors.New("published archive lacks source coverage")
	}
	collected := make(map[string]bool)
	for _, source := range manifest.SourceCoverage.Sources {
		if _, ok := collected[source.Target]; ok {
			return nil, errors.New("published archive has duplicate source coverage")
		}
		collected[source.Target] = source.Collected
	}
	// Validate the published artifacts only when a local copy would be
	// retired: one the archive collected, or a replaced source's. A copy that
	// is only kept (another source the archive did not collect) never costs a
	// re-validation of the whole archive.
	retirable := false
	for target := range localTargets {
		if collected[target] || slices.Contains(intent.ReplacedSources, target) {
			retirable = true
			break
		}
	}
	if !retirable {
		tr.forgetKeptCollectionCacheVerdicts(intent.TestID, intent.IntentToken)
		tr.collectionCacheVerdicts.Store(verdict, struct{}{})
		return nil, nil
	}
	if localRoot != nil {
		if err := validateOrphanArchiveArtifacts(ctx, localRoot, manifest, int64(len(data)), currentArchiveBackend().Backend); err != nil {
			return nil, err
		}
	}
	return manifest, nil
}

func verifyCollectionCacheForCleanup(ctx context.Context, source *cachedArchiveSource) error {
	directory, err := source.root.Open(".")
	if err != nil {
		return err
	}
	entries, readErr := directory.ReadDir(maxCollectionCacheDirectoryEntries + 1)
	_ = directory.Close()
	if readErr != nil && readErr != io.EOF {
		return readErr
	}
	expected := map[string]bool{"receipt.json": true}
	for _, descriptor := range source.receipt.Files {
		expected[descriptor.Name] = true
	}
	if source.hasOptionalReceipt {
		expected[collectionOptionalReceiptFileName] = true
		for _, descriptor := range source.optionalFiles {
			expected[descriptor.Name] = true
		}
	}
	if len(entries) != len(expected) {
		return errors.New("collection cache contains unexpected files")
	}
	for _, entry := range entries {
		if !expected[entry.Name()] || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return errors.New("collection cache contains unexpected entries")
		}
	}
	allDescriptors := append(append([]collectionCachedFile(nil), source.receipt.Files...), source.optionalFiles...)
	for _, descriptor := range allDescriptors {
		file, info, err := openArchiveArtifactForReadAt(source.root, descriptor.Name)
		if err != nil {
			return err
		}
		if info.Size() != descriptor.Bytes {
			_ = file.Close()
			return errors.New("cached payload size changed before cleanup")
		}
		hash := sha256.New()
		n, err := copyArchiveArtifactContext(ctx, hash, io.LimitReader(file, descriptor.Bytes+1))
		_ = file.Close()
		if err != nil {
			return err
		}
		if n != descriptor.Bytes || hex.EncodeToString(hash.Sum(nil)) != descriptor.SHA256 {
			return errors.New("cached payload changed before cleanup")
		}
	}
	return collectionCacheCleanupContextError(ctx)
}

// Cleanup runs separately from publication retries. Large confirmed copies must
// not delay new durable publication jobs; both workers share source file fences.
func (tr *TestRunner) runCollectionCacheCleanup(ctx context.Context) {
	ticker := time.NewTicker(archiveFinalizationRetryInterval)
	defer ticker.Stop()
	var warning collectionCleanupWarning
	for {
		attempt, cancel := context.WithTimeout(ctx, archiveFinalizationAttemptTimeout)
		err := tr.retirePublishedCollectionCaches(attempt)
		cancel()
		if ctx.Err() == nil && warning.shouldLog(err, time.Now()) {
			slog.Warn("archive collection cache cleanup incomplete (repeats are logged at most hourly)", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
