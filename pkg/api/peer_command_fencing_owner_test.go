package api

import (
	"bytes"
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A controller ID without APEXLOAD_CONTROLLER_ID is "<hostname>/<uuid>", so
// the lease owner token "<controller ID>/<nonce>/<attempt>" has more than two
// slashes. The sender-term check must still tie the row to the envelope's
// source controller (it compared only the part before the first slash, and
// refused every primary and worker command from such controllers).
func TestVerifyPeerSenderHoldsLeaseControllerIDWithSlash(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "owner.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	srv := &Server{haExecution: true, store: store}

	const controllerID = "controller-2/71b13845-0c6a-404d-8cf7-399ee2a285a9"
	owner := controllerID + "/" + newExecutionLeaseProcessNonce() + "/1"
	leaseName, err := storage.ExecutionLeaseNameForSlot(0)
	if err != nil {
		t.Fatal(err)
	}
	acquired, lease, err := store.TryAcquireSchedulerLeaseTerm(leaseName, owner, time.Now().UTC(), time.Minute)
	if err != nil || !acquired || lease == nil {
		t.Fatalf("acquire: acquired=%v lease=%v err=%v", acquired, lease, err)
	}
	peer := verifiedPeerInfo{SourceController: controllerID, SenderOwner: owner, SenderGeneration: lease.Generation}
	if !srv.verifyPeerSenderHoldsLease(context.Background(), 0, peer) {
		t.Fatal("sender holding the slot 0 lease with a controller ID containing '/' was refused")
	}
	for name, mutate := range map[string]func(*verifiedPeerInfo){
		"hostname only":       func(p *verifiedPeerInfo) { p.SourceController = "controller-2" },
		"other controller":    func(p *verifiedPeerInfo) { p.SourceController = "controller-3/0d1e" },
		"other generation":    func(p *verifiedPeerInfo) { p.SenderGeneration++ },
		"other owner token":   func(p *verifiedPeerInfo) { p.SenderOwner = strings.TrimSuffix(owner, "/1") + "/2" },
		"controller as owner": func(p *verifiedPeerInfo) { p.SenderOwner = controllerID },
	} {
		forged := peer
		mutate(&forged)
		if srv.verifyPeerSenderHoldsLease(context.Background(), 0, forged) {
			t.Fatalf("%s: forged sender accepted", name)
		}
	}
}

// End to end: a primary whose controller ID has the default "<hostname>/<uuid>"
// shape sends a primary-only command to a worker. The HA lab caught every such
// command refused with "sender primary execution lease term has ended".
func TestPrimaryCommandToWorkerWithSlashControllerIDs(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "peer.json")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x6a}, 32), nil)
	store := newMultiSlotMemoryLeaseStore(t, "slash-ids.db")
	primary := startWP24ControllerNode(t, store, "controller-2/71b13845-0c6a-404d-8cf7-399ee2a285a9", keyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)
	worker := startWP24ControllerNode(t, store, "controller-1/d31257e4-0e47-41d6-99dd-093cb8ec36f9", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	for _, node := range []*wp24TestNode{primary, worker} {
		if err := node.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register %s: %v", node.srv.controllerID, err)
		}
	}
	code, err := primary.srv.postInternalPeerCommand(context.Background(), 1, "grant-wake", grantWakeRequest{}, nil, internalCommandMaxBodyBytes)
	if code == http.StatusForbidden {
		t.Fatalf("primary-only command from a '/' controller ID refused: (%d, %v)", code, err)
	}
	if code == 0 && err != nil {
		t.Fatalf("grant-wake did not reach the worker: %v", err)
	}
}
