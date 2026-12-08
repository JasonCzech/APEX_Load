package storage

import (
	"github.com/jasonczech/apexload/pkg/runcontract"
)

const (
	scaleoutPhase5HardeningMigrationName = "scaleout-phase5-hardening"

	postgresLiveTablesSlotGuardFunctionName = "apexload_guard_live_tables_slot"
	postgresLiveTablesSlotGuardTriggerName  = "apexload_live_tables_slot_guard"
	sqliteLiveTablesSlotGuardInsertName     = "apexload_live_tables_slot_guard_insert"
	sqliteLiveTablesSlotGuardUpdateName     = "apexload_live_tables_slot_guard_update"
	sqliteLiveTablesSlotGuardDeleteName     = "apexload_live_tables_slot_guard_delete"
)

var (
	sqliteLiveTablesSlotGuardInsertSQL = `CREATE TRIGGER ` + sqliteLiveTablesSlotGuardInsertName + ` BEFORE INSERT ON live_tables WHEN NEW.owner_lease_name GLOB 'controller-execution-slot-*' BEGIN SELECT RAISE(ABORT, 'worker-slot live tables require PostgreSQL'); END`
	sqliteLiveTablesSlotGuardUpdateSQL = `CREATE TRIGGER ` + sqliteLiveTablesSlotGuardUpdateName + ` BEFORE UPDATE ON live_tables WHEN NEW.owner_lease_name GLOB 'controller-execution-slot-*' OR OLD.owner_lease_name GLOB 'controller-execution-slot-*' BEGIN SELECT RAISE(ABORT, 'worker-slot live tables require PostgreSQL'); END`
	sqliteLiveTablesSlotGuardDeleteSQL = `CREATE TRIGGER ` + sqliteLiveTablesSlotGuardDeleteName + ` BEFORE DELETE ON live_tables WHEN OLD.owner_lease_name GLOB 'controller-execution-slot-*' BEGIN SELECT RAISE(ABORT, 'worker-slot live tables require PostgreSQL'); END`

	postgresLiveTablesSlotGuardFunctionSQL = `CREATE OR REPLACE FUNCTION ` + postgresLiveTablesSlotGuardFunctionName + `()
		RETURNS TRIGGER AS $body$
		BEGIN
			IF TG_OP = 'DELETE' THEN
				IF OLD.owner_lease_name LIKE 'controller-execution-slot-%'
					AND COALESCE(OLD.state, '') <> 'closed'
					AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
					RAISE EXCEPTION 'live_tables row % (owner_lease_name %, state %) requires a slot-aware controller build',
						OLD.id, OLD.owner_lease_name, OLD.state;
				END IF;
				RETURN OLD;
			END IF;
			IF (
				NEW.owner_lease_name LIKE 'controller-execution-slot-%'
				OR (TG_OP = 'UPDATE' AND OLD.owner_lease_name LIKE 'controller-execution-slot-%')
			) AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
				RAISE EXCEPTION 'live_tables row % (owner_lease_name %) requires a slot-aware controller build',
					NEW.id,
					CASE WHEN NEW.owner_lease_name LIKE 'controller-execution-slot-%' THEN NEW.owner_lease_name ELSE OLD.owner_lease_name END;
			END IF;
			RETURN NEW;
		END;
		$body$ LANGUAGE plpgsql`

	postgresLiveTablesSlotGuardTriggerSQL = `CREATE TRIGGER ` + postgresLiveTablesSlotGuardTriggerName + `
		BEFORE INSERT OR UPDATE OR DELETE ON live_tables
		FOR EACH ROW EXECUTE FUNCTION ` + postgresLiveTablesSlotGuardFunctionName + `()`

	postgresReplaySessionSlotGuardV113FunctionSQL = `CREATE OR REPLACE FUNCTION ` + postgresReplaySessionSlotGuardFunctionName + `()
		RETURNS TRIGGER AS $body$
		BEGIN
			IF TG_OP = 'DELETE' THEN
				IF OLD.execution_slot <> 0
					AND OLD.expires_at > clock_timestamp()
					AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
					RAISE EXCEPTION 'replay_session_leases row % on execution_slot % requires a slot-aware controller build',
						OLD.session_id, OLD.execution_slot;
				END IF;
				RETURN OLD;
			END IF;
			IF (NEW.execution_slot <> 0 OR (TG_OP = 'UPDATE' AND OLD.execution_slot <> 0))
				AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
				RAISE EXCEPTION 'replay_session_leases row % on execution_slot % requires a slot-aware controller build',
					NEW.session_id,
					CASE WHEN NEW.execution_slot <> 0 THEN NEW.execution_slot ELSE OLD.execution_slot END;
			END IF;
			RETURN NEW;
		END;
		$body$ LANGUAGE plpgsql`

	postgresTestsSlotGuardV113FunctionSQL = buildPostgresTestsSlotGuardV113()
	postgresLeaseSlotGuardV113FunctionSQL = buildPostgresLeaseSlotGuardV113()
)

func buildPostgresTestsSlotGuardV113() string {
	terminalIn := sqlLiteralIn(runcontract.TerminalRunStatuses)
	return `CREATE OR REPLACE FUNCTION apexload_guard_tests_slot()
		RETURNS TRIGGER AS $body$
		BEGIN
			IF TG_OP = 'DELETE' THEN
				IF (OLD.execution_slot <> 0 OR OLD.grant_slot <> 0 OR OLD.intended_slot <> 0)
					AND NOT (OLD.placement_state = 'completed' AND OLD.status IN ` + terminalIn + `)
					AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
					RAISE EXCEPTION 'tests row % (slot %, grant_slot %, intended_slot %) requires a slot-aware controller build',
						OLD.id, OLD.execution_slot, OLD.grant_slot, OLD.intended_slot;
				END IF;
				RETURN OLD;
			END IF;
			IF (
				(NEW.execution_slot <> 0 OR NEW.grant_slot <> 0 OR NEW.intended_slot <> 0)
				OR (TG_OP = 'UPDATE' AND (OLD.execution_slot <> 0 OR OLD.grant_slot <> 0 OR OLD.intended_slot <> 0))
			) AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
				RAISE EXCEPTION 'tests row % (slot %, grant_slot %, intended_slot %) requires a slot-aware controller build',
					NEW.id, NEW.execution_slot, NEW.grant_slot, NEW.intended_slot;
			END IF;
			RETURN NEW;
		END;
		$body$ LANGUAGE plpgsql`
}

func buildPostgresLeaseSlotGuardV113() string {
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

// scaleoutPhase5HardeningMigration (114) adds SQLite/PostgreSQL slot-awareness
// guards for live_tables, aligns non-slot-aware lease guards with worker quota
// reservations and open worker live tables, and unblocks cleanup of expired
// worker replay session tombstones and completed worker test rows.
func scaleoutPhase5HardeningMigration() schemaMigration {
	return schemaMigration{
		version: 114,
		name:    scaleoutPhase5HardeningMigrationName,
		sqlite: []string{
			sqliteLiveTablesSlotGuardInsertSQL,
			sqliteLiveTablesSlotGuardUpdateSQL,
			sqliteLiveTablesSlotGuardDeleteSQL,
		},
		postgres: []string{
			postgresLiveTablesSlotGuardFunctionSQL,
			postgresPinSearchPathStmt(postgresLiveTablesSlotGuardFunctionName),
			postgresLiveTablesSlotGuardTriggerSQL,
			postgresReplaySessionSlotGuardV113FunctionSQL,
			postgresPinSearchPathStmt(postgresReplaySessionSlotGuardFunctionName),
			postgresTestsSlotGuardV113FunctionSQL,
			postgresPinSearchPathStmt(postgresTestsSlotGuardFunctionName),
			postgresLeaseSlotGuardV113FunctionSQL,
			postgresPinSearchPathStmt(postgresLeaseSlotGuardFunctionName),
		},
	}
}
