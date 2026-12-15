package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// stagedHARInLease stages one verified HAR inside a live transfer lease, as a
// remote archive fetch does (target-NNN under the lease directory).
func stagedHARInLease(t *testing.T, lease *archiveTransferLease, generation string) stagedRemoteHAR {
	t.Helper()
	content := []byte(`{"log":{"entries":[]}}`)
	sum := sha256.Sum256(content)
	dir := filepath.Join(lease.path, "target-000")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, generation+".har")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return stagedRemoteHAR{entry: RunArchiveEvidenceArtifact{Name: "browser_har_" + generation + ".har", Kind: storage.EvidenceKindHARNative, Fidelity: "native", SourceIdentity: "source-a", SourceGeneration: generation, Sequence: 1, Bytes: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}, path: path}
}

// The archive merge moves a staged HAR out of its bundle's transfer lease
// under the capacity lock, so another run's inventory walk never sees it
// vanish part way; a refused move leaves it staged and the merge copies it.
func TestMergeMovesStagedHAROutOfTheLeaseUnderTheCapacityLock(t *testing.T) {
	root := transferCapacitySandbox(t, 1<<20)
	lease, err := reserveArchiveTransfer(context.Background(), 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lease.close() })
	original := renameStagedHAR
	t.Cleanup(func() { renameStagedHAR = original })
	var renames, lockHeld int
	renameStagedHAR = func(from, to string) error {
		renames++
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if release, err := lockArchiveNamespaceAt(ctx, root, "_transfer_locks", "capacity.lock"); err == nil {
			release()
		} else {
			lockHeld++
		}
		return os.Rename(from, to)
	}
	accept := func(RunArchiveEvidenceArtifact) (string, error) { return storage.EvidenceReceiptAccepted, nil }

	staged := stagedHARInLease(t, lease, strings.Repeat("7", 32))
	working := t.TempDir()
	var manifest RunArchiveManifest
	bundles := []remoteArchiveBundle{{target: "a", hars: []stagedRemoteHAR{staged}, transferLease: lease}}
	if err := mergeRemoteHARArtifacts(working, &manifest, bundles, accept, &archiveOutputBudget{root: working, remaining: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if renames != 1 || lockHeld != 1 {
		t.Fatalf("renames=%d with the capacity lock held=%d; want the one move made under the lock", renames, lockHeld)
	}
	if len(manifest.BrowserHARArtifacts) != 1 {
		t.Fatalf("merged HARs: %+v omitted %v", manifest.BrowserHARArtifacts, manifest.BrowserHAROmitted)
	}
	if _, err := os.Stat(staged.path); !os.IsNotExist(err) {
		t.Fatalf("moved HAR still staged: %v", err)
	}

	// A replaced reservation refuses the move: the HAR stays staged and the
	// merge falls back to its verified copy.
	marker := filepath.Join(lease.path, archiveTransferReservation)
	content, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	replaceFileWithNewIdentity(t, marker, content)
	staged = stagedHARInLease(t, lease, strings.Repeat("8", 32))
	working = t.TempDir()
	manifest = RunArchiveManifest{}
	bundles = []remoteArchiveBundle{{target: "a", hars: []stagedRemoteHAR{staged}, transferLease: lease}}
	if err := mergeRemoteHARArtifacts(working, &manifest, bundles, accept, &archiveOutputBudget{root: working, remaining: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if renames != 1 || len(manifest.BrowserHARArtifacts) != 1 {
		t.Fatalf("refused move: renames=%d merged %+v omitted %v; want a copy and no rename", renames, manifest.BrowserHARArtifacts, manifest.BrowserHAROmitted)
	}
	if _, err := os.Stat(staged.path); err != nil {
		t.Fatalf("a refused move removed the staged HAR: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(working, staged.entry.Name)); err != nil || !strings.Contains(string(got), `"entries"`) {
		t.Fatalf("copied HAR = %q, %v", got, err)
	}
}

// replaceFileWithNewIdentity replaces path with the same bytes under a new
// file identity. It writes beside the file and renames over it, so the old
// inode is still in use when the new one is allocated: deleting and recreating
// in place can reuse the inode number on Linux (ext4), and os.SameFile would
// then see the "replacement" as the original.
func replaceFileWithNewIdentity(t *testing.T, path string, content []byte) {
	t.Helper()
	original, err := lstatIdentity(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := path + ".replacement"
	if err := os.WriteFile(replacement, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	replaced, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(original, replaced) {
		t.Fatalf("replacement of %s kept its file identity", path)
	}
}

// A recorded identity is read when recorded. On Windows os.Lstat would read it
// at the first comparison, from whatever replaced the file by then, and the
// lease could not tell its directory or reservation from a replacement.
func TestLstatIdentityDoesNotMatchALaterReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "marker")
	if err := os.WriteFile(path, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recorded, err := lstatIdentity(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := path + ".replacement"
	if err := os.WriteFile(replacement, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	current, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(recorded, current) {
		t.Fatal("a recorded identity matched the file that replaced it")
	}
	if _, err := lstatIdentity(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("a missing path has no identity")
	}
}
