package storage

import "github.com/jasonczech/apexload/pkg/runcontract"

const (
	scaleoutSlotGuardAndScaleRevisionMigrationName = "scaleout-slot-guard-and-scale-revision"
)

var postgresLeaseSlotGuardV115FunctionSQL = buildPostgresLeaseSlotGuardV115()

// buildPostgresLeaseSlotGuardV115 decouples worker scheduler-lease acquisitions
// and renewals from slot 0's scheduler_leases row lock (SO-09): worker lease
// writes take only a shared lock (FOR SHARE) on controller_slot_guard_state,
// while non-slot-aware slot-0 acquisitions serialize against workers by taking
// the exclusive row lock on controller_slot_guard_state.
func buildPostgresLeaseSlotGuardV115() string {
	finishedProvIn := sqlLiteralIn(provisioningRequestFinishedStatuses)
	extraBlockers := ` OR EXISTS (SELECT 1 FROM fleet_pools WHERE execution_slot > 0) OR EXISTS (SELECT 1 FROM execution_targets WHERE execution_slot > 0)` +
		` OR EXISTS (SELECT 1 FROM provisioning_requests WHERE execution_slot > 0 AND LOWER(TRIM(COALESCE(status, ''))) NOT IN ` + finishedProvIn + `) OR EXISTS (SELECT 1 FROM capacity_instance_intents WHERE execution_slot > 0 AND state <> 'terminated')` +
		` OR EXISTS (SELECT 1 FROM controller_scale_state WHERE desired_slots > 1 OR held_desired_replicas > 0 OR draining_slots_json <> '[]' OR manual_drain_slots_json <> '[]' OR retired_slots_json <> '[]' OR retiring_instance_id <> '')` +
		` OR EXISTS (SELECT 1 FROM test_quota_reservations WHERE execution_slot >= 1)` +
		` OR EXISTS (SELECT 1 FROM live_tables WHERE owner_lease_name LIKE 'controller-execution-slot-%' AND state <> 'closed')`
	terminalIn := sqlLiteralIn(runcontract.TerminalRunStatuses)
	return `CREATE OR REPLACE FUNCTION apexload_guard_scheduler_leases_slot_aware()
		RETURNS TRIGGER AS $body$
		DECLARE
			v_leader_aware BOOLEAN;
		BEGIN
			IF TG_WHEN = 'BEFORE' THEN
				IF pg_trigger_depth() <= 1 THEN
					NEW.slot_aware := (COALESCE(current_setting('apexload.slot_aware', true), '') = '1');
					IF NEW.name = 'controller-execution-leader' AND NOT NEW.slot_aware THEN
						IF TG_OP = 'UPDATE' AND (
							(OLD.worker_lease_until IS NOT NULL AND OLD.worker_lease_until > clock_timestamp())
							OR EXISTS (
								SELECT 1 FROM scheduler_leases
								WHERE name LIKE 'controller-execution-slot-%' AND expires_at > clock_timestamp()
							)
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
					INSERT INTO controller_slot_guard_state (id, slot_aware)
					VALUES (1, FALSE)
					ON CONFLICT (id) DO UPDATE SET slot_aware = FALSE;
					IF (NEW.worker_lease_until IS NOT NULL AND NEW.worker_lease_until > clock_timestamp()) OR EXISTS (
						SELECT 1 FROM scheduler_leases
						WHERE name LIKE 'controller-execution-slot-%' AND expires_at > clock_timestamp()
					) OR EXISTS (
						SELECT 1 FROM tests
						WHERE (execution_slot >= 1 OR grant_slot > 0)
						  AND placement_state <> 'completed'
						  AND (status IS NULL OR status NOT IN ` + terminalIn + ` OR placement_state = 'in_window')
					) OR EXISTS (
						SELECT 1 FROM replay_session_leases
						WHERE execution_slot >= 1
						  AND state = 'active'
						  AND expires_at > clock_timestamp()
					) OR EXISTS (
						SELECT 1 FROM tests t
						WHERE t.execution_slot >= 1
						  AND (
							EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = t.id AND COALESCE(j.refresh_token, '') = '')
							OR EXISTS (
								SELECT 1 FROM run_archive_collection_intents c
								WHERE c.test_id = t.id
								  AND c.project_id = t.project_id
								  AND c.test_start_time = t.start_time
								  AND c.resolved = 0
								  AND c.exhausted = 0
							)
						  )
					)` + extraBlockers + ` THEN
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

// scaleoutSlotGuardAndScaleRevisionMigration (115) decouples PostgreSQL worker
// lease writes from slot 0's scheduler_leases row lock via
// controller_slot_guard_state (SO-09) and adds controller_scale_state.revision
// for optimistic CAS (SO-50).
func scaleoutSlotGuardAndScaleRevisionMigration() schemaMigration {
	return schemaMigration{
		version: 115,
		name:    scaleoutSlotGuardAndScaleRevisionMigrationName,
		sqlite: []string{
			`CREATE TABLE controller_slot_guard_state (
				id INTEGER PRIMARY KEY CHECK (id = 1),
				slot_aware INTEGER NOT NULL DEFAULT 0
			)`,
			`UPDATE scheduler_leases SET worker_lease_until = NULL WHERE name = 'controller-execution-leader'`,
			`INSERT INTO controller_slot_guard_state (id, slot_aware)
				VALUES (1, COALESCE((SELECT CASE WHEN slot_aware THEN 1 ELSE 0 END FROM scheduler_leases WHERE name = 'controller-execution-leader'), 0))
				ON CONFLICT(id) DO NOTHING`,
			`ALTER TABLE controller_scale_state ADD COLUMN revision INTEGER NOT NULL DEFAULT 1`,
		},
		postgres: []string{
			`CREATE TABLE controller_slot_guard_state (
				id BIGINT PRIMARY KEY CONSTRAINT controller_slot_guard_state_singleton CHECK (id = 1),
				slot_aware BOOLEAN NOT NULL DEFAULT FALSE
			)`,
			postgresLeaseSlotGuardV115FunctionSQL,
			postgresPinSearchPathStmt(postgresLeaseSlotGuardFunctionName),
			`UPDATE scheduler_leases SET worker_lease_until = NULL WHERE name = 'controller-execution-leader' AND set_config('apexload.slot_aware', '1', true) = '1'`,
			`INSERT INTO controller_slot_guard_state (id, slot_aware)
				VALUES (1, COALESCE((SELECT slot_aware FROM scheduler_leases WHERE name = 'controller-execution-leader'), FALSE))
				ON CONFLICT (id) DO NOTHING`,
			`ALTER TABLE controller_scale_state ADD COLUMN revision BIGINT NOT NULL DEFAULT 1`,
		},
	}
}
