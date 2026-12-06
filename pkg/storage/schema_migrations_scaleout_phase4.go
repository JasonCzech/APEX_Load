package storage

import (
	"github.com/jasonczech/apexload/pkg/runcontract"
)

const (
	controllerScaleStateMigrationName = "controller-scale-state"

	postgresControllerScaleStateSlotGuardFunctionName = "apexload_guard_controller_scale_state_slot"
	postgresControllerScaleStateSlotGuardTriggerName  = "apexload_controller_scale_state_slot_guard"
	sqliteControllerScaleStateSlotGuardInsertName     = "apexload_controller_scale_state_slot_guard_insert"
	sqliteControllerScaleStateSlotGuardUpdateName     = "apexload_controller_scale_state_slot_guard_update"
	sqliteControllerScaleStateSlotGuardDeleteName     = "apexload_controller_scale_state_slot_guard_delete"
)

var (
	sqliteControllerScaleStateSlotGuardInsertSQL = `CREATE TRIGGER ` + sqliteControllerScaleStateSlotGuardInsertName + ` BEFORE INSERT ON controller_scale_state WHEN NEW.desired_slots > 1 OR NEW.held_desired_replicas > 0 OR NEW.draining_slots_json <> '[]' OR NEW.manual_drain_slots_json <> '[]' OR NEW.retired_slots_json <> '[]' OR NEW.retiring_instance_id <> '' BEGIN SELECT RAISE(ABORT, 'multi-controller scale-out state requires PostgreSQL'); END`
	sqliteControllerScaleStateSlotGuardUpdateSQL = `CREATE TRIGGER ` + sqliteControllerScaleStateSlotGuardUpdateName + ` BEFORE UPDATE ON controller_scale_state WHEN NEW.desired_slots > 1 OR OLD.desired_slots > 1 OR NEW.held_desired_replicas > 0 OR OLD.held_desired_replicas > 0 OR NEW.draining_slots_json <> '[]' OR OLD.draining_slots_json <> '[]' OR NEW.manual_drain_slots_json <> '[]' OR OLD.manual_drain_slots_json <> '[]' OR NEW.retired_slots_json <> '[]' OR OLD.retired_slots_json <> '[]' OR NEW.retiring_instance_id <> '' OR OLD.retiring_instance_id <> '' BEGIN SELECT RAISE(ABORT, 'multi-controller scale-out state requires PostgreSQL'); END`
	sqliteControllerScaleStateSlotGuardDeleteSQL = `CREATE TRIGGER ` + sqliteControllerScaleStateSlotGuardDeleteName + ` BEFORE DELETE ON controller_scale_state WHEN OLD.desired_slots > 1 OR OLD.held_desired_replicas > 0 OR OLD.draining_slots_json <> '[]' OR OLD.manual_drain_slots_json <> '[]' OR OLD.retired_slots_json <> '[]' OR OLD.retiring_instance_id <> '' BEGIN SELECT RAISE(ABORT, 'multi-controller scale-out state requires PostgreSQL'); END`

	postgresControllerScaleStateSlotGuardFunctionSQL = `CREATE OR REPLACE FUNCTION ` + postgresControllerScaleStateSlotGuardFunctionName + `()
		RETURNS TRIGGER AS $body$
		BEGIN
			IF (
				(TG_OP <> 'DELETE' AND (NEW.desired_slots > 1 OR NEW.held_desired_replicas > 0 OR NEW.draining_slots_json <> '[]' OR NEW.manual_drain_slots_json <> '[]' OR NEW.retired_slots_json <> '[]' OR NEW.retiring_instance_id <> ''))
				OR (TG_OP <> 'INSERT' AND (OLD.desired_slots > 1 OR OLD.held_desired_replicas > 0 OR OLD.draining_slots_json <> '[]' OR OLD.manual_drain_slots_json <> '[]' OR OLD.retired_slots_json <> '[]' OR OLD.retiring_instance_id <> ''))
			) AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
				RAISE EXCEPTION 'controller_scale_state scale-out state (desired_slots %, held_desired_replicas %) requires a slot-aware controller build',
					CASE WHEN TG_OP <> 'DELETE' THEN NEW.desired_slots ELSE OLD.desired_slots END,
					CASE WHEN TG_OP <> 'DELETE' THEN NEW.held_desired_replicas ELSE OLD.held_desired_replicas END;
			END IF;
			IF TG_OP = 'DELETE' THEN
				RETURN OLD;
			END IF;
			RETURN NEW;
		END;
		$body$ LANGUAGE plpgsql`

	postgresControllerScaleStateSlotGuardTriggerSQL = `CREATE TRIGGER ` + postgresControllerScaleStateSlotGuardTriggerName + `
		BEFORE INSERT OR UPDATE OR DELETE ON controller_scale_state
		FOR EACH ROW EXECUTE FUNCTION ` + postgresControllerScaleStateSlotGuardFunctionName + `()`

	postgresLeaseSlotGuardV112FunctionSQL = buildPostgresLeaseSlotGuardV112()
)

func buildPostgresLeaseSlotGuardV112() string {
	extraBlockers := ` OR EXISTS (SELECT 1 FROM fleet_pools WHERE execution_slot > 0) OR EXISTS (SELECT 1 FROM execution_targets WHERE execution_slot > 0)` +
		` OR EXISTS (SELECT 1 FROM provisioning_requests WHERE execution_slot > 0) OR EXISTS (SELECT 1 FROM capacity_instance_intents WHERE execution_slot > 0 AND state <> 'terminated')` +
		` OR EXISTS (SELECT 1 FROM controller_scale_state WHERE desired_slots > 1 OR held_desired_replicas > 0 OR draining_slots_json <> '[]' OR manual_drain_slots_json <> '[]' OR retired_slots_json <> '[]' OR retiring_instance_id <> '')`
	terminalIn := sqlLiteralIn(runcontract.TerminalRunStatuses)
	return `CREATE OR REPLACE FUNCTION apexload_guard_scheduler_leases_slot_aware()
		RETURNS TRIGGER AS $body$
		DECLARE
			v_leader_aware BOOLEAN;
			v_leader_until TIMESTAMPTZ;
			v_max_worker_until TIMESTAMPTZ;
		BEGIN
			IF TG_WHEN = 'BEFORE' THEN
				IF pg_trigger_depth() <= 1 THEN
					NEW.slot_aware := (COALESCE(current_setting('apexload.slot_aware', true), '') = '1');
					IF NEW.name = 'controller-execution-leader' AND NOT NEW.slot_aware THEN
						IF TG_OP = 'UPDATE' AND OLD.worker_lease_until IS NOT NULL AND OLD.worker_lease_until > clock_timestamp() THEN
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
			IF NEW.name = 'controller-execution-leader' AND NOT NEW.slot_aware THEN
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
			ELSIF LEFT(NEW.name, 26) = 'controller-execution-slot-' THEN
				IF NEW.expires_at > clock_timestamp() THEN
					UPDATE scheduler_leases
					SET worker_lease_until = GREATEST(COALESCE(worker_lease_until, NEW.expires_at), NEW.expires_at)
					WHERE name = 'controller-execution-leader' AND slot_aware = TRUE;
					IF NOT FOUND THEN
						RAISE EXCEPTION 'worker execution lease % requires a slot-aware primary lease row', NEW.name;
					END IF;
				ELSE
					SELECT slot_aware, worker_lease_until
					INTO v_leader_aware, v_leader_until
					FROM scheduler_leases
					WHERE name = 'controller-execution-leader'
					FOR UPDATE;
					IF FOUND AND v_leader_aware AND (v_leader_until IS NULL OR (TG_OP = 'UPDATE' AND v_leader_until <= OLD.expires_at)) THEN
						SELECT MAX(expires_at)
						INTO v_max_worker_until
						FROM scheduler_leases
						WHERE name LIKE 'controller-execution-slot-%'
						  AND name <> NEW.name
						  AND expires_at > clock_timestamp();
						UPDATE scheduler_leases
						SET worker_lease_until = v_max_worker_until
						WHERE name = 'controller-execution-leader' AND slot_aware = TRUE;
					END IF;
				END IF;
			END IF;
			RETURN NULL;
		END;
		$body$ LANGUAGE plpgsql`
}

// controllerScaleStateMigration (112) persists the controller fleet autoscaling,
// draining, and slot-retirement state machine owned by Primary (slot 0) (WP4.1).
func controllerScaleStateMigration() schemaMigration {
	return schemaMigration{
		version: 112,
		name:    controllerScaleStateMigrationName,
		sqlite: []string{
			`CREATE TABLE controller_scale_state (
				id INTEGER PRIMARY KEY CHECK (id = 1),
				desired_slots INTEGER NOT NULL DEFAULT 1 CHECK (desired_slots >= 1),
				held_desired_replicas INTEGER NOT NULL DEFAULT 0 CHECK (held_desired_replicas >= 0),
				draining_slots_json TEXT NOT NULL DEFAULT '[]',
				manual_drain_slots_json TEXT NOT NULL DEFAULT '[]',
				retired_slots_json TEXT NOT NULL DEFAULT '[]',
				retiring_instance_id TEXT NOT NULL DEFAULT '',
				last_scale_out_at DATETIME NULL,
				last_scale_in_at DATETIME NULL,
				updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`INSERT INTO controller_scale_state (id, desired_slots) VALUES (1, 1)`,
			sqliteControllerScaleStateSlotGuardInsertSQL,
			sqliteControllerScaleStateSlotGuardUpdateSQL,
			sqliteControllerScaleStateSlotGuardDeleteSQL,
		},
		postgres: []string{
			`CREATE TABLE controller_scale_state (
				id BIGINT PRIMARY KEY CONSTRAINT controller_scale_state_singleton CHECK (id = 1),
				desired_slots BIGINT NOT NULL DEFAULT 1 CONSTRAINT controller_scale_state_desired_slots_positive CHECK (desired_slots >= 1),
				held_desired_replicas BIGINT NOT NULL DEFAULT 0 CONSTRAINT controller_scale_state_held_desired_replicas_nonnegative CHECK (held_desired_replicas >= 0),
				draining_slots_json TEXT NOT NULL DEFAULT '[]',
				manual_drain_slots_json TEXT NOT NULL DEFAULT '[]',
				retired_slots_json TEXT NOT NULL DEFAULT '[]',
				retiring_instance_id TEXT NOT NULL DEFAULT '',
				last_scale_out_at TIMESTAMPTZ NULL,
				last_scale_in_at TIMESTAMPTZ NULL,
				updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`INSERT INTO controller_scale_state (id, desired_slots) VALUES (1, 1)`,
			postgresControllerScaleStateSlotGuardFunctionSQL,
			postgresPinSearchPathStmt(postgresControllerScaleStateSlotGuardFunctionName),
			postgresControllerScaleStateSlotGuardTriggerSQL,
			postgresLeaseSlotGuardV112FunctionSQL,
			postgresPinSearchPathStmt(postgresLeaseSlotGuardFunctionName),
		},
	}
}
