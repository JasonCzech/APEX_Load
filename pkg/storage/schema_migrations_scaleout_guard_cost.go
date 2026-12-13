package storage

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

const scaleoutSlotGuardCostMigrationName = "scaleout-slot-guard-cost"

// The partial indexes migration 120 adds (on both dialects, same text) for the slot-0 guard's existence
// checks. Each holds only the rows its check looks for (worker-owned work
// that is still open), so a check is an empty index probe however many
// finished worker rows a database kept from a time scale-out was on. Their
// predicates repeat the check's own conditions word for word, which is what
// lets the planner prove the check may use them.
var slotGuardCostV120Indexes = []string{
	`CREATE INDEX idx_tests_execution_slot ON tests(execution_slot) WHERE execution_slot >= 1 AND placement_state <> 'completed'`,
	`CREATE INDEX idx_tests_grant_slot ON tests(grant_slot) WHERE grant_slot > 0 AND placement_state <> 'completed'`,
	`CREATE INDEX idx_replay_session_leases_expires_at_execution_slot ON replay_session_leases(expires_at, execution_slot) WHERE execution_slot >= 1 AND state = 'active'`,
	`CREATE INDEX idx_provisioning_requests_status_execution_slot ON provisioning_requests(status, execution_slot) WHERE execution_slot > 0 AND LOWER(TRIM(COALESCE(status, ''))) NOT IN ` + sqlLiteralIn(provisioningRequestFinishedStatuses),
	`CREATE INDEX idx_capacity_instance_intents_state_execution_slot ON capacity_instance_intents(state, execution_slot) WHERE execution_slot > 0 AND state <> 'terminated'`,
	`CREATE INDEX idx_live_tables_owner_lease_name ON live_tables(owner_lease_name) WHERE owner_lease_name LIKE 'controller-execution-slot-%' AND state <> 'closed'`,
}

// The extended statistics migration 120 adds, and the ANALYZE that fills
// them. A check is an EXISTS, which the planner runs as a scan stopped at the
// first match; it takes the partial index only when it expects few matches.
// Judged column by column, finished worker rows (slot >= 1) and open slot-0
// rows make an open worker row look common, so without these the planner may
// prefer a sequential scan that reads the whole table to find nothing. The
// provisioning check's status expression has no statistics of its own
// without one. ANALYZE runs here so the plans are right from the first
// renewal, not from the next autoanalyze.
var postgresSlotGuardCostV120Statistics = []string{
	`CREATE STATISTICS apexload_stx_tests_execution_slot_placement (mcv) ON execution_slot, placement_state FROM tests`,
	`CREATE STATISTICS apexload_stx_tests_grant_slot_placement (mcv) ON grant_slot, placement_state FROM tests`,
	`CREATE STATISTICS apexload_stx_replay_session_leases_slot_state (mcv) ON execution_slot, state FROM replay_session_leases`,
	`CREATE STATISTICS apexload_stx_provisioning_requests_slot_status (mcv) ON execution_slot, (LOWER(TRIM(COALESCE(status, '')))) FROM provisioning_requests`,
	`CREATE STATISTICS apexload_stx_capacity_instance_intents_slot_state (mcv) ON execution_slot, state FROM capacity_instance_intents`,
	`ANALYZE tests, replay_session_leases, provisioning_requests, capacity_instance_intents`,
}

var postgresLeaseSlotGuardV120FunctionSQL = buildPostgresLeaseSlotGuardV120()

// leaseSlotGuardV120Blockers are migration 120's existence checks for
// worker-owned state, in the order the guard ORs them: any one true refuses a
// non-slot-aware slot-0 write. They are migration 115's checks without
// worker_lease_until, the tests and archive checks rewritten as described at
// buildPostgresLeaseSlotGuardV120.
func leaseSlotGuardV120Blockers() []string {
	finishedProvIn := sqlLiteralIn(provisioningRequestFinishedStatuses)
	terminalIn := sqlLiteralIn(runcontract.TerminalRunStatuses)
	openRun := `placement_state <> 'completed' AND (status IS NULL OR status NOT IN ` + terminalIn + ` OR placement_state = 'in_window')`
	return []string{
		`EXISTS (SELECT 1 FROM scheduler_leases WHERE name LIKE 'controller-execution-slot-%' AND expires_at > clock_timestamp())`,
		`EXISTS (SELECT 1 FROM tests WHERE execution_slot >= 1 AND ` + openRun + `)`,
		`EXISTS (SELECT 1 FROM tests WHERE grant_slot > 0 AND ` + openRun + `)`,
		`EXISTS (SELECT 1 FROM replay_session_leases WHERE execution_slot >= 1 AND state = 'active' AND expires_at > clock_timestamp())`,
		`EXISTS (SELECT 1 FROM archive_finalization_jobs j JOIN tests t ON t.id = j.test_id WHERE COALESCE(j.refresh_token, '') = '' AND t.execution_slot >= 1)`,
		`EXISTS (SELECT 1 FROM run_archive_collection_intents c JOIN tests t ON t.id = c.test_id WHERE c.resolved = 0 AND c.exhausted = 0 AND c.project_id = t.project_id AND c.test_start_time = t.start_time AND t.execution_slot >= 1)`,
		`EXISTS (SELECT 1 FROM fleet_pools WHERE execution_slot > 0)`,
		`EXISTS (SELECT 1 FROM execution_targets WHERE execution_slot > 0)`,
		`EXISTS (SELECT 1 FROM provisioning_requests WHERE execution_slot > 0 AND LOWER(TRIM(COALESCE(status, ''))) NOT IN ` + finishedProvIn + `)`,
		`EXISTS (SELECT 1 FROM capacity_instance_intents WHERE execution_slot > 0 AND state <> 'terminated')`,
		`EXISTS (SELECT 1 FROM controller_scale_state WHERE desired_slots > 1 OR held_desired_replicas > 0 OR draining_slots_json <> '[]' OR manual_drain_slots_json <> '[]' OR retired_slots_json <> '[]' OR retiring_instance_id <> '')`,
		`EXISTS (SELECT 1 FROM test_quota_reservations WHERE execution_slot >= 1)`,
		`EXISTS (SELECT 1 FROM live_tables WHERE owner_lease_name LIKE 'controller-execution-slot-%' AND state <> 'closed')`,
	}
}

// buildPostgresLeaseSlotGuardV120 is migration 115's lease guard
// (buildPostgresLeaseSlotGuardV115) with the same refusals, made cheap for a
// controller that renews slot 0 without the slot-awareness mark (scale-out
// off, or an older build), which runs every check on every renewal:
//
//   - worker_lease_until is no longer read. Go code stopped writing it with
//     migration 115 (115 cleared it, and a non-slot-aware slot-0 write still
//     sets it NULL here), and every live worker lease it summarized is a
//     scheduler_leases row the live-worker-lease check already sees.
//   - The tests check's OR over execution_slot and grant_slot is two EXISTS,
//     one per column, and every check that could step over finished worker
//     rows has a partial index holding only open ones
//     (slotGuardCostV120Indexes). EXISTS (A OR B) is EXISTS A OR
//     EXISTS B, so the answer is the same.
//   - The archive check starts from the pending archive work (unrefreshed
//     finalization jobs, unresolved collection intents; small queues) and
//     looks up each one's run by primary key, instead of visiting every
//     worker run ever recorded. EXISTS t (slot >= 1 AND (EXISTS j OR EXISTS
//     c)) is EXISTS (t, j) OR EXISTS (t, c) with the same conditions.
//   - The guard row is locked as before but rewritten only when it changes.
//     The upsert took the row's FOR NO KEY UPDATE lock (it changes no key
//     column), which is what serializes this write against worker lease
//     writes (they read the row FOR SHARE); SELECT ... FOR NO KEY UPDATE
//     takes the same lock on the latest committed version. When the row
//     already says FALSE the upsert would have written FALSE over FALSE:
//     no reader can tell (nothing reads the row's version, and the table
//     has no triggers), so it is skipped and a renewal no longer leaves a
//     dead row version behind. A missing or TRUE row is written as before.
func buildPostgresLeaseSlotGuardV120() string {
	return `CREATE OR REPLACE FUNCTION apexload_guard_scheduler_leases_slot_aware()
		RETURNS TRIGGER AS $body$
		DECLARE
			v_leader_aware BOOLEAN;
			v_guard_aware BOOLEAN;
		BEGIN
			IF TG_WHEN = 'BEFORE' THEN
				IF pg_trigger_depth() <= 1 THEN
					NEW.slot_aware := (COALESCE(current_setting('apexload.slot_aware', true), '') = '1');
					IF NEW.name = 'controller-execution-leader' AND NOT NEW.slot_aware THEN
						IF TG_OP = 'UPDATE' AND EXISTS (
							SELECT 1 FROM scheduler_leases
							WHERE name LIKE 'controller-execution-slot-%' AND expires_at > clock_timestamp()
						) THEN
							RAISE EXCEPTION 'non-slot-aware controller cannot acquire controller-execution-leader while worker execution slots or worker-owned work exist';
						END IF;
						NEW.worker_lease_until := NULL;
					END IF;
				END IF;
				IF LEFT(NEW.name, 26) = 'controller-execution-slot-' THEN
					IF NOT NEW.slot_aware THEN
						RAISE EXCEPTION 'worker execution lease % requires a slot-aware controller build', NEW.name;
					END IF;
					IF NEW.name !~ '^controller-execution-slot-[1-9][0-9]*$' THEN
						RAISE EXCEPTION 'invalid worker execution lease name %', NEW.name;
					END IF;
				END IF;
				RETURN NEW;
			END IF;
			IF NEW.name = 'controller-execution-leader' THEN
				IF NEW.slot_aware THEN
					IF NOT EXISTS (SELECT 1 FROM controller_slot_guard_state WHERE id = 1 AND slot_aware = TRUE) THEN
						INSERT INTO controller_slot_guard_state (id, slot_aware)
						VALUES (1, TRUE)
						ON CONFLICT (id) DO UPDATE SET slot_aware = TRUE;
					END IF;
				ELSE
					SELECT slot_aware
					INTO v_guard_aware
					FROM controller_slot_guard_state
					WHERE id = 1
					FOR NO KEY UPDATE;
					IF NOT FOUND OR v_guard_aware IS DISTINCT FROM FALSE THEN
						INSERT INTO controller_slot_guard_state (id, slot_aware)
						VALUES (1, FALSE)
						ON CONFLICT (id) DO UPDATE SET slot_aware = FALSE;
					END IF;
					IF ` + strings.Join(leaseSlotGuardV120Blockers(), "\n\t\t\t\t\t  OR ") + `
					THEN
						RAISE EXCEPTION 'non-slot-aware controller cannot acquire controller-execution-leader while worker execution slots or worker-owned work exist';
					END IF;
				END IF;
			ELSIF LEFT(NEW.name, 26) = 'controller-execution-slot-' THEN
				IF NEW.expires_at > clock_timestamp() THEN
					SELECT slot_aware
					INTO v_leader_aware
					FROM controller_slot_guard_state
					WHERE id = 1
					FOR SHARE;
					IF NOT FOUND OR NOT COALESCE(v_leader_aware, FALSE) THEN
						RAISE EXCEPTION 'worker execution lease % requires a slot-aware primary lease row', NEW.name;
					END IF;
				END IF;
			END IF;
			RETURN NULL;
		END;
		$body$ LANGUAGE plpgsql`
}

// scaleoutSlotGuardCostMigration (120) makes the PostgreSQL slot-0 lease
// guard cheap for a controller renewing slot 0 without the slot-awareness
// mark (scale-out off, or an older build) and drops its worker_lease_until
// check (buildPostgresLeaseSlotGuardV120); the refusals are unchanged.
// SQLite has no worker slots and no lease guard function; it gets the same
// indexes only so both dialects declare the same ones (schema lint L7). They
// stay empty there, since no SQLite row has a worker slot.
func scaleoutSlotGuardCostMigration() schemaMigration {
	postgres := append([]string{}, slotGuardCostV120Indexes...)
	postgres = append(postgres, postgresSlotGuardCostV120Statistics...)
	postgres = append(postgres,
		postgresLeaseSlotGuardV120FunctionSQL,
		postgresPinSearchPathStmt(postgresLeaseSlotGuardFunctionName),
	)
	return schemaMigration{
		version:  120,
		name:     scaleoutSlotGuardCostMigrationName,
		sqlite:   append([]string{}, slotGuardCostV120Indexes...),
		postgres: postgres,
	}
}
