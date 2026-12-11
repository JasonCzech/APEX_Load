//go:build postgres_integration

package storage

import (
	"context"
	"testing"
)

func TestSlotZeroQuotaLedgerBackfillPostgres(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "m1_slot0_ledger_backfill")
	s := pg.SQLiteStore
	runSlotZeroQuotaLedgerBackfillScenario(t, s, true, func(t *testing.T) {
		ctx := context.Background()
		if _, err := s.db.ExecContext(ctx, `CREATE FUNCTION m1_backfill_fail_one() RETURNS trigger LANGUAGE plpgsql AS $body$
			BEGIN
				IF NEW.test_id = '`+slotZeroBackfillFailingRunID+`' THEN
					RAISE EXCEPTION 'm1 injected failure';
				END IF;
				RETURN NEW;
			END
			$body$`); err != nil {
			t.Fatalf("install the failing-insert function: %v", err)
		}
		if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER m1_backfill_fail_one BEFORE INSERT ON test_quota_reservations
			FOR EACH ROW EXECUTE FUNCTION m1_backfill_fail_one()`); err != nil {
			t.Fatalf("install the failing-insert trigger: %v", err)
		}
	})
}
