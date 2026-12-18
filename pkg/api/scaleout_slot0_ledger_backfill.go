package api

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

// slotZeroQuotaLedgerBackfillStore writes the quota ledger rows of active
// slot-0 runs that were started without one.
type slotZeroQuotaLedgerBackfillStore interface {
	BackfillSlotZeroQuotaReservationsIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, admissionVUsers map[string]int) (bool, int, error)
}

// noteAcquireRecoveryStep reports a slot-0 acquisition recovery step to the
// test hook, if one is set.
func (tr *TestRunner) noteAcquireRecoveryStep(step string) {
	if hook := tr.acquireRecoveryStepHook; hook != nil {
		hook(step)
	}
}

// backfillSlotZeroQuotaLedger gives every active slot-0 run without a
// test_quota_reservations row one, under the slot-0 lease term. A run started
// while scale-out was off wrote none, and worker grants and scale-out slot-0
// starts count only ledger rows, so without this they admit past the project
// limit. A loaded run reserves the figure its start is admitted on with
// scale-out on (admissionQuotaVUsers); storage computes the rest from the
// stored workload. Callers run it with scale-out on, on slot 0, before any
// start is admitted.
func (tr *TestRunner) backfillSlotZeroQuotaLedger() error {
	store, ok := tr.testStore.(slotZeroQuotaLedgerBackfillStore)
	if !ok || tr.leadership == nil {
		return nil
	}
	ownerID, generation := tr.leadership.executionLeaseTerm()
	if ownerID == "" || generation == 0 {
		return errNotExecutionLeader
	}
	figures := make(map[string]int)
	tr.mu.RLock()
	for id, test := range tr.tests {
		if test != nil && managedTestEffectiveOwnerSlot(test) == 0 && runcontract.LoadGeneratingRunStatuses.Contains(test.Status) {
			figures[id] = tr.admissionQuotaVUsers(test)
		}
	}
	tr.mu.RUnlock()
	ctx, cancel := tr.executionOperationContext(context.Background())
	defer cancel()
	var held bool
	var inserted int
	err := tr.trackDurableWrite(func() error {
		var err error
		held, inserted, err = store.BackfillSlotZeroQuotaReservationsIfLeaseHeld(ctx, ownerID, generation, figures)
		return err
	})
	if err != nil {
		return err
	}
	if !held {
		return fmt.Errorf("%w: slot-0 lease term lost during the quota ledger backfill", errNotExecutionLeader)
	}
	if inserted > 0 {
		slog.Info("backfilled quota ledger rows for slot-0 runs started without scale-out", "runs", inserted)
	}
	return nil
}
