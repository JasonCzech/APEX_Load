package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

const (
	testsPlacementAndGrantMigrationName            = "tests-placement-and-grant"
	testQuotaReservationsMigrationName             = "test-quota-reservations"
	fleetPoolsAndTargetsExecutionSlotMigrationName = "fleet-pools-and-targets-execution-slot"
	capacityIntentsExecutionSlotMigrationName      = "capacity-intents-execution-slot"

	postgresRunChangePlacementFunctionName    = "apexload_log_run_change_placement"
	postgresRunChangePlacementTriggerName     = "apexload_run_change_tests_placement"
	sqliteRunChangePlacementUpdateTriggerName = "apexload_run_change_placement_update"

	postgresTestQuotaReservationsSlotGuardFunctionName = "apexload_guard_test_quota_reservations_slot"
	postgresTestQuotaReservationsSlotGuardTriggerName  = "apexload_test_quota_reservations_slot_guard"
	sqliteTestQuotaReservationsSlotGuardInsertName     = "apexload_test_quota_reservations_slot_guard_insert"
	sqliteTestQuotaReservationsSlotGuardUpdateName     = "apexload_test_quota_reservations_slot_guard_update"
	sqliteTestQuotaReservationsSlotGuardDeleteName     = "apexload_test_quota_reservations_slot_guard_delete"

	postgresFleetPoolsSlotGuardFunctionName = "apexload_guard_fleet_pools_slot"
	postgresFleetPoolsSlotGuardTriggerName  = "apexload_fleet_pools_slot_guard"
	sqliteFleetPoolsSlotGuardInsertName     = "apexload_fleet_pools_slot_guard_insert"
	sqliteFleetPoolsSlotGuardUpdateName     = "apexload_fleet_pools_slot_guard_update"
	sqliteFleetPoolsSlotGuardDeleteName     = "apexload_fleet_pools_slot_guard_delete"

	postgresExecutionTargetsSlotGuardFunctionName = "apexload_guard_execution_targets_slot"
	postgresExecutionTargetsSlotGuardTriggerName  = "apexload_execution_targets_slot_guard"
	sqliteExecutionTargetsSlotGuardInsertName     = "apexload_execution_targets_slot_guard_insert"
	sqliteExecutionTargetsSlotGuardUpdateName     = "apexload_execution_targets_slot_guard_update"
	sqliteExecutionTargetsSlotGuardDeleteName     = "apexload_execution_targets_slot_guard_delete"

	postgresProvisioningRequestsSlotGuardFunctionName = "apexload_guard_provisioning_requests_slot"
	postgresProvisioningRequestsSlotGuardTriggerName  = "apexload_provisioning_requests_slot_guard"
	sqliteProvisioningRequestsSlotGuardInsertName     = "apexload_provisioning_requests_slot_guard_insert"
	sqliteProvisioningRequestsSlotGuardUpdateName     = "apexload_provisioning_requests_slot_guard_update"
	sqliteProvisioningRequestsSlotGuardDeleteName     = "apexload_provisioning_requests_slot_guard_delete"

	postgresCapacityInstanceIntentsSlotGuardFunctionName = "apexload_guard_capacity_instance_intents_slot"
	postgresCapacityInstanceIntentsSlotGuardTriggerName  = "apexload_capacity_instance_intents_slot_guard"
	sqliteCapacityInstanceIntentsSlotGuardInsertName     = "apexload_capacity_instance_intents_slot_guard_insert"
	sqliteCapacityInstanceIntentsSlotGuardUpdateName     = "apexload_capacity_instance_intents_slot_guard_update"
	sqliteCapacityInstanceIntentsSlotGuardDeleteName     = "apexload_capacity_instance_intents_slot_guard_delete"
)

var (
	// placementRunChangeTrackedColumns are tracked by Migration 107's additive
	// run_change_log trigger without altering sealed baseline triggers.
	placementRunChangeTrackedColumns = []string{
		"execution_slot",
		"placement_state",
		"intended_slot",
		"grant_slot",
		"grant_owner_id",
		"grant_generation",
		"grant_id",
		"reserved_vusers",
	}

	sqliteTestsSlotGuardInsertV107TriggerSQL = `CREATE TRIGGER apexload_tests_slot_guard_insert BEFORE INSERT ON tests WHEN NEW.execution_slot <> 0 OR NEW.grant_slot <> 0 OR NEW.intended_slot <> 0 BEGIN SELECT RAISE(ABORT, 'multi-controller execution slots require PostgreSQL'); END`
	sqliteTestsSlotGuardUpdateV107TriggerSQL = `CREATE TRIGGER apexload_tests_slot_guard_update BEFORE UPDATE ON tests WHEN NEW.execution_slot <> 0 OR OLD.execution_slot <> 0 OR NEW.grant_slot <> 0 OR OLD.grant_slot <> 0 OR NEW.intended_slot <> 0 OR OLD.intended_slot <> 0 BEGIN SELECT RAISE(ABORT, 'multi-controller execution slots require PostgreSQL'); END`
	sqliteTestsSlotGuardDeleteV107TriggerSQL = `CREATE TRIGGER apexload_tests_slot_guard_delete BEFORE DELETE ON tests WHEN OLD.execution_slot <> 0 OR OLD.grant_slot <> 0 OR OLD.intended_slot <> 0 BEGIN SELECT RAISE(ABORT, 'multi-controller execution slots require PostgreSQL'); END`

	postgresTestsSlotGuardV107FunctionSQL = `CREATE OR REPLACE FUNCTION apexload_guard_tests_slot()
		RETURNS TRIGGER AS $body$
		BEGIN
			IF (
				(TG_OP <> 'DELETE' AND (NEW.execution_slot <> 0 OR NEW.grant_slot <> 0 OR NEW.intended_slot <> 0))
				OR (TG_OP <> 'INSERT' AND (OLD.execution_slot <> 0 OR OLD.grant_slot <> 0 OR OLD.intended_slot <> 0))
			) AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
				RAISE EXCEPTION 'tests row % (slot %, grant_slot %, intended_slot %) requires a slot-aware controller build',
					CASE WHEN TG_OP <> 'DELETE' THEN NEW.id ELSE OLD.id END,
					CASE WHEN TG_OP <> 'DELETE' THEN NEW.execution_slot ELSE OLD.execution_slot END,
					CASE WHEN TG_OP <> 'DELETE' THEN NEW.grant_slot ELSE OLD.grant_slot END,
					CASE WHEN TG_OP <> 'DELETE' THEN NEW.intended_slot ELSE OLD.intended_slot END;
			END IF;
			IF TG_OP = 'DELETE' THEN
				RETURN OLD;
			END IF;
			RETURN NEW;
		END;
		$body$ LANGUAGE plpgsql`

	postgresRunChangePlacementFunctionSQL = `CREATE OR REPLACE FUNCTION ` + postgresRunChangePlacementFunctionName + `()
		RETURNS TRIGGER AS $body$
		DECLARE
			current_xid TEXT := pg_current_xact_id()::text;
			change_revision BIGINT;
		BEGIN
			IF TG_OP = 'UPDATE' AND NOT (` + rowChangedSQL(storeDialectPostgres, placementRunChangeTrackedColumns) + `) THEN
				RETURN NEW;
			END IF;
			IF current_setting('apexload.run_change_revision_xid', true) IS DISTINCT FROM current_xid THEN
				IF current_setting('apexload.start_admission_revision_xid', true) IS DISTINCT FROM current_xid THEN
					PERFORM 1 FROM scheduler_content_revision WHERE id = 1 FOR UPDATE;
					PERFORM 1 FROM start_admission_revision WHERE id = 1 FOR UPDATE;
				END IF;
				UPDATE run_change_revision SET revision = revision + 1 WHERE id = 1 RETURNING revision INTO change_revision;
				PERFORM set_config('apexload.run_change_revision_xid', current_xid, true);
				PERFORM set_config('apexload.run_change_revision', change_revision::text, true);
			ELSE
				change_revision := current_setting('apexload.run_change_revision')::bigint;
			END IF;
			IF TG_OP = 'UPDATE' AND OLD.id IS DISTINCT FROM NEW.id THEN
				INSERT INTO run_change_log (revision, test_id, op, changed_at) VALUES (change_revision, OLD.id, 'delete', now())
					ON CONFLICT (revision, test_id) DO UPDATE SET op = EXCLUDED.op;
			END IF;
			INSERT INTO run_change_log (revision, test_id, op, changed_at) VALUES (change_revision, NEW.id, 'upsert', now())
				ON CONFLICT (revision, test_id) DO UPDATE SET op = EXCLUDED.op;
			RETURN NEW;
		END;
		$body$ LANGUAGE plpgsql`

	postgresRunChangePlacementTriggerSQL = `CREATE CONSTRAINT TRIGGER ` + postgresRunChangePlacementTriggerName +
		` AFTER UPDATE OF ` + strings.Join(placementRunChangeTrackedColumns, ", ") +
		` ON tests DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ` + postgresRunChangePlacementFunctionName + `()`

	sqliteRunChangePlacementUpdateTriggerSQL = `CREATE TRIGGER ` + sqliteRunChangePlacementUpdateTriggerName +
		` AFTER UPDATE OF ` + strings.Join(placementRunChangeTrackedColumns, ", ") +
		` ON tests WHEN (OLD.id IS NOT NULL OR NEW.id IS NOT NULL) AND (` +
		rowChangedSQL(storeDialectSQLite, placementRunChangeTrackedColumns) +
		`) AND NOT (` + runChangeDifferenceSQL(storeDialectSQLite) + `) BEGIN ` +
		`UPDATE run_change_revision SET revision = revision + 1 WHERE id = 1; ` +
		`INSERT INTO run_change_log (revision, test_id, op, changed_at) SELECT revision, OLD.id, 'delete', CURRENT_TIMESTAMP FROM run_change_revision WHERE id = 1 AND OLD.id IS NOT NEW.id AND OLD.id IS NOT NULL; ` +
		`INSERT INTO run_change_log (revision, test_id, op, changed_at) SELECT revision, NEW.id, 'upsert', CURRENT_TIMESTAMP FROM run_change_revision WHERE id = 1 AND NEW.id IS NOT NULL; END`

	postgresTestQuotaReservationsSlotGuardFunctionSQL = postgresExecutionSlotGuardFunctionSQL(postgresTestQuotaReservationsSlotGuardFunctionName, "test_quota_reservations", "test_id")
	postgresTestQuotaReservationsSlotGuardTriggerSQL  = postgresExecutionSlotGuardTriggerSQL(postgresTestQuotaReservationsSlotGuardTriggerName, "test_quota_reservations", postgresTestQuotaReservationsSlotGuardFunctionName)
	sqliteTestQuotaReservationsSlotGuardInsertSQL     = sqliteExecutionSlotGuardInsertTriggerSQL(sqliteTestQuotaReservationsSlotGuardInsertName, "test_quota_reservations", "worker-slot quota reservations require PostgreSQL")
	sqliteTestQuotaReservationsSlotGuardUpdateSQL     = sqliteExecutionSlotGuardUpdateTriggerSQL(sqliteTestQuotaReservationsSlotGuardUpdateName, "test_quota_reservations", "worker-slot quota reservations require PostgreSQL")
	sqliteTestQuotaReservationsSlotGuardDeleteSQL     = sqliteExecutionSlotGuardDeleteTriggerSQL(sqliteTestQuotaReservationsSlotGuardDeleteName, "test_quota_reservations", "worker-slot quota reservations require PostgreSQL")

	postgresFleetPoolsSlotGuardFunctionSQL = postgresExecutionSlotGuardFunctionSQL(postgresFleetPoolsSlotGuardFunctionName, "fleet_pools", "id")
	postgresFleetPoolsSlotGuardTriggerSQL  = postgresExecutionSlotGuardTriggerSQL(postgresFleetPoolsSlotGuardTriggerName, "fleet_pools", postgresFleetPoolsSlotGuardFunctionName)
	sqliteFleetPoolsSlotGuardInsertSQL     = sqliteExecutionSlotGuardInsertTriggerSQL(sqliteFleetPoolsSlotGuardInsertName, "fleet_pools", "worker-slot fleet pools require PostgreSQL")
	sqliteFleetPoolsSlotGuardUpdateSQL     = sqliteExecutionSlotGuardUpdateTriggerSQL(sqliteFleetPoolsSlotGuardUpdateName, "fleet_pools", "worker-slot fleet pools require PostgreSQL")
	sqliteFleetPoolsSlotGuardDeleteSQL     = sqliteExecutionSlotGuardDeleteTriggerSQL(sqliteFleetPoolsSlotGuardDeleteName, "fleet_pools", "worker-slot fleet pools require PostgreSQL")

	postgresExecutionTargetsSlotGuardFunctionSQL = postgresExecutionSlotGuardFunctionSQL(postgresExecutionTargetsSlotGuardFunctionName, "execution_targets", "id")
	postgresExecutionTargetsSlotGuardTriggerSQL  = postgresExecutionSlotGuardTriggerSQL(postgresExecutionTargetsSlotGuardTriggerName, "execution_targets", postgresExecutionTargetsSlotGuardFunctionName)
	sqliteExecutionTargetsSlotGuardInsertSQL     = sqliteExecutionSlotGuardInsertTriggerSQL(sqliteExecutionTargetsSlotGuardInsertName, "execution_targets", "worker-slot execution targets require PostgreSQL")
	sqliteExecutionTargetsSlotGuardUpdateSQL     = sqliteExecutionSlotGuardUpdateTriggerSQL(sqliteExecutionTargetsSlotGuardUpdateName, "execution_targets", "worker-slot execution targets require PostgreSQL")
	sqliteExecutionTargetsSlotGuardDeleteSQL     = sqliteExecutionSlotGuardDeleteTriggerSQL(sqliteExecutionTargetsSlotGuardDeleteName, "execution_targets", "worker-slot execution targets require PostgreSQL")

	postgresProvisioningRequestsSlotGuardFunctionSQL = postgresExecutionSlotGuardFunctionSQL(postgresProvisioningRequestsSlotGuardFunctionName, "provisioning_requests", "id")
	postgresProvisioningRequestsSlotGuardTriggerSQL  = postgresExecutionSlotGuardTriggerSQL(postgresProvisioningRequestsSlotGuardTriggerName, "provisioning_requests", postgresProvisioningRequestsSlotGuardFunctionName)
	sqliteProvisioningRequestsSlotGuardInsertSQL     = sqliteExecutionSlotGuardInsertTriggerSQL(sqliteProvisioningRequestsSlotGuardInsertName, "provisioning_requests", "worker-slot provisioning requests require PostgreSQL")
	sqliteProvisioningRequestsSlotGuardUpdateSQL     = sqliteExecutionSlotGuardUpdateTriggerSQL(sqliteProvisioningRequestsSlotGuardUpdateName, "provisioning_requests", "worker-slot provisioning requests require PostgreSQL")
	sqliteProvisioningRequestsSlotGuardDeleteSQL     = sqliteExecutionSlotGuardDeleteTriggerSQL(sqliteProvisioningRequestsSlotGuardDeleteName, "provisioning_requests", "worker-slot provisioning requests require PostgreSQL")

	postgresCapacityInstanceIntentsSlotGuardFunctionSQL = postgresExecutionSlotGuardFunctionSQL(postgresCapacityInstanceIntentsSlotGuardFunctionName, "capacity_instance_intents", "id")
	postgresCapacityInstanceIntentsSlotGuardTriggerSQL  = postgresExecutionSlotGuardTriggerSQL(postgresCapacityInstanceIntentsSlotGuardTriggerName, "capacity_instance_intents", postgresCapacityInstanceIntentsSlotGuardFunctionName)
	sqliteCapacityInstanceIntentsSlotGuardInsertSQL     = sqliteExecutionSlotGuardInsertTriggerSQL(sqliteCapacityInstanceIntentsSlotGuardInsertName, "capacity_instance_intents", "worker-slot capacity intents require PostgreSQL")
	sqliteCapacityInstanceIntentsSlotGuardUpdateSQL     = sqliteExecutionSlotGuardUpdateTriggerSQL(sqliteCapacityInstanceIntentsSlotGuardUpdateName, "capacity_instance_intents", "worker-slot capacity intents require PostgreSQL")
	sqliteCapacityInstanceIntentsSlotGuardDeleteSQL     = sqliteExecutionSlotGuardDeleteTriggerSQL(sqliteCapacityInstanceIntentsSlotGuardDeleteName, "capacity_instance_intents", "worker-slot capacity intents require PostgreSQL")

	postgresLeaseSlotGuardV107FunctionSQL = buildPostgresLeaseSlotGuardV107To110(false, false)
	postgresLeaseSlotGuardV109FunctionSQL = buildPostgresLeaseSlotGuardV107To110(true, false)
	postgresLeaseSlotGuardV110FunctionSQL = buildPostgresLeaseSlotGuardV107To110(true, true)
)

func postgresExecutionSlotGuardFunctionSQL(fnName, table, pkCol string) string {
	return `CREATE OR REPLACE FUNCTION ` + fnName + `()
		RETURNS TRIGGER AS $body$
		BEGIN
			IF ((TG_OP <> 'DELETE' AND NEW.execution_slot <> 0) OR (TG_OP <> 'INSERT' AND OLD.execution_slot <> 0))
				AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
				RAISE EXCEPTION '` + table + ` row % on execution_slot % requires a slot-aware controller build',
					CASE WHEN TG_OP <> 'DELETE' THEN NEW.` + pkCol + ` ELSE OLD.` + pkCol + ` END,
					CASE WHEN TG_OP <> 'DELETE' AND NEW.execution_slot <> 0 THEN NEW.execution_slot ELSE OLD.execution_slot END;
			END IF;
			IF TG_OP = 'DELETE' THEN
				RETURN OLD;
			END IF;
			RETURN NEW;
		END;
		$body$ LANGUAGE plpgsql`
}

func postgresExecutionSlotGuardTriggerSQL(triggerName, table, fnName string) string {
	return `CREATE TRIGGER ` + triggerName + `
		BEFORE INSERT OR UPDATE OR DELETE ON ` + table + `
		FOR EACH ROW EXECUTE FUNCTION ` + fnName + `()`
}

func sqliteExecutionSlotGuardInsertTriggerSQL(triggerName, table, msg string) string {
	return `CREATE TRIGGER ` + triggerName + ` BEFORE INSERT ON ` + table + ` WHEN NEW.execution_slot <> 0 BEGIN SELECT RAISE(ABORT, '` + msg + `'); END`
}

func sqliteExecutionSlotGuardUpdateTriggerSQL(triggerName, table, msg string) string {
	return `CREATE TRIGGER ` + triggerName + ` BEFORE UPDATE ON ` + table + ` WHEN NEW.execution_slot <> 0 OR OLD.execution_slot <> 0 BEGIN SELECT RAISE(ABORT, '` + msg + `'); END`
}

func sqliteExecutionSlotGuardDeleteTriggerSQL(triggerName, table, msg string) string {
	return `CREATE TRIGGER ` + triggerName + ` BEFORE DELETE ON ` + table + ` WHEN OLD.execution_slot <> 0 BEGIN SELECT RAISE(ABORT, '` + msg + `'); END`
}

func postgresPinSearchPathStmt(fnName string) string {
	return `DO $$ BEGIN EXECUTE format('ALTER FUNCTION %I.` + fnName + `() SET search_path = %I, pg_temp', current_schema(), current_schema()); END $$`
}

func buildPostgresLeaseSlotGuardV107To110(includePoolsTargets, includeIntents bool) string {
	extraBlockers := ""
	if includePoolsTargets {
		extraBlockers += ` OR EXISTS (SELECT 1 FROM fleet_pools WHERE execution_slot > 0) OR EXISTS (SELECT 1 FROM execution_targets WHERE execution_slot > 0)`
	}
	if includeIntents {
		extraBlockers += ` OR EXISTS (SELECT 1 FROM provisioning_requests WHERE execution_slot > 0) OR EXISTS (SELECT 1 FROM capacity_instance_intents WHERE execution_slot > 0 AND state <> 'terminated')`
	}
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
					WHERE (execution_slot >= 1 OR grant_slot > 0 OR placement_state IN ('bound_idle', 'granted', 'in_window'))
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

// testsPlacementAndGrantMigration (107) adds durable ownership-regime state
// (placement_state), advisory intended_slot, grant-term fencing columns, and
// reserved_vusers to tests, backfills existing rows before attaching the
// additive run_change_log trigger, and upgrades slot-aware triggers.
func testsPlacementAndGrantMigration() schemaMigration {
	activeIn := sqlLiteralIn(runcontract.LoadGeneratingRunStatuses)
	preExecIn := sqlLiteralIn(runcontract.PreExecutionRunStatuses)
	terminalIn := sqlLiteralIn(runcontract.TerminalRunStatuses)

	backfillInWindow := `UPDATE tests SET placement_state = 'in_window', intended_slot = execution_slot WHERE status IN ` + activeIn + ` OR (status IN ` + terminalIn + ` AND (EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = tests.id AND COALESCE(j.refresh_token, '') = '' AND NOT EXISTS (SELECT 1 FROM run_archives a WHERE a.test_id = tests.id)) OR EXISTS (SELECT 1 FROM run_archive_collection_intents c WHERE c.test_id = tests.id AND c.project_id = tests.project_id AND c.test_start_time = tests.start_time AND c.resolved = 0 AND c.exhausted = 0)))`
	backfillBoundIdle := `UPDATE tests SET placement_state = 'bound_idle', intended_slot = execution_slot WHERE placement_state = 'unbound' AND COALESCE(execution_generation, 0) > 0 AND status IN ` + preExecIn
	backfillCompleted := `UPDATE tests SET placement_state = 'completed', intended_slot = execution_slot WHERE placement_state = 'unbound' AND status IN ` + terminalIn

	return schemaMigration{
		version: 107,
		name:    testsPlacementAndGrantMigrationName,
		sqlite: []string{
			`ALTER TABLE tests ADD COLUMN placement_state TEXT NOT NULL DEFAULT 'unbound' CHECK (placement_state IN ('unbound', 'bound_idle', 'granted', 'in_window', 'completed'))`,
			`ALTER TABLE tests ADD COLUMN intended_slot INTEGER NOT NULL DEFAULT 0 CHECK (intended_slot >= 0)`,
			`ALTER TABLE tests ADD COLUMN grant_slot INTEGER NOT NULL DEFAULT 0 CHECK (grant_slot >= 0)`,
			`ALTER TABLE tests ADD COLUMN grant_owner_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE tests ADD COLUMN grant_generation INTEGER NOT NULL DEFAULT 0 CHECK (grant_generation >= 0)`,
			`ALTER TABLE tests ADD COLUMN grant_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE tests ADD COLUMN reserved_vusers INTEGER NOT NULL DEFAULT 0 CHECK (reserved_vusers >= 0)`,
			`CREATE INDEX idx_tests_execution_slot_placement_state ON tests(execution_slot, placement_state)`,
			`CREATE INDEX idx_tests_grant_slot_placement_state ON tests(grant_slot, placement_state)`,
			`CREATE INDEX idx_tests_placement_state_status ON tests(placement_state, status)`,
			backfillInWindow,
			backfillBoundIdle,
			backfillCompleted,
			sqliteRunChangePlacementUpdateTriggerSQL,
			`DROP TRIGGER IF EXISTS ` + sqliteTestsSlotGuardInsertTriggerName,
			sqliteTestsSlotGuardInsertV107TriggerSQL,
			`DROP TRIGGER IF EXISTS ` + sqliteTestsSlotGuardUpdateTriggerName,
			sqliteTestsSlotGuardUpdateV107TriggerSQL,
			`DROP TRIGGER IF EXISTS ` + sqliteTestsSlotGuardDeleteTriggerName,
			sqliteTestsSlotGuardDeleteV107TriggerSQL,
		},
		postgres: []string{
			`ALTER TABLE tests ADD COLUMN placement_state TEXT NOT NULL DEFAULT 'unbound' CONSTRAINT tests_placement_state_valid CHECK (placement_state IN ('unbound', 'bound_idle', 'granted', 'in_window', 'completed'))`,
			`ALTER TABLE tests ADD COLUMN intended_slot BIGINT NOT NULL DEFAULT 0 CONSTRAINT tests_intended_slot_nonnegative CHECK (intended_slot >= 0)`,
			`ALTER TABLE tests ADD COLUMN grant_slot BIGINT NOT NULL DEFAULT 0 CONSTRAINT tests_grant_slot_nonnegative CHECK (grant_slot >= 0)`,
			`ALTER TABLE tests ADD COLUMN grant_owner_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE tests ADD COLUMN grant_generation BIGINT NOT NULL DEFAULT 0 CONSTRAINT tests_grant_generation_nonnegative CHECK (grant_generation >= 0)`,
			`ALTER TABLE tests ADD COLUMN grant_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE tests ADD COLUMN reserved_vusers BIGINT NOT NULL DEFAULT 0 CONSTRAINT tests_reserved_vusers_nonnegative CHECK (reserved_vusers >= 0)`,
			`CREATE INDEX idx_tests_execution_slot_placement_state ON tests(execution_slot, placement_state)`,
			`CREATE INDEX idx_tests_grant_slot_placement_state ON tests(grant_slot, placement_state)`,
			`CREATE INDEX idx_tests_placement_state_status ON tests(placement_state, status)`,
			backfillInWindow,
			backfillBoundIdle,
			backfillCompleted,
			postgresRunChangePlacementFunctionSQL,
			postgresPinSearchPathStmt(postgresRunChangePlacementFunctionName),
			postgresRunChangePlacementTriggerSQL,
			postgresTestsSlotGuardV107FunctionSQL,
			postgresPinSearchPathStmt(postgresTestsSlotGuardFunctionName),
			postgresLeaseSlotGuardV107FunctionSQL,
			postgresPinSearchPathStmt(postgresLeaseSlotGuardFunctionName),
		},
	}
}

// testQuotaReservationsMigration (108) creates the Primary-owned durable quota
// reservation ledger and backfills active 'in_window' rows.
func testQuotaReservationsMigration() schemaMigration {
	loadGenIn := sqlLiteralIn(runcontract.LoadGeneratingRunStatuses)
	return schemaMigration{
		version: 108,
		name:    testQuotaReservationsMigrationName,
		sqlite: []string{
			`CREATE TABLE test_quota_reservations (
				test_id TEXT PRIMARY KEY REFERENCES tests(id) ON DELETE CASCADE,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				execution_slot INTEGER NOT NULL DEFAULT 0 CHECK (execution_slot >= 0),
				state TEXT NOT NULL CHECK (state IN ('granted', 'active')),
				reserved_vusers INTEGER NOT NULL CHECK (reserved_vusers >= 0),
				pool_id TEXT NOT NULL DEFAULT '',
				recommended_generators_json TEXT NOT NULL DEFAULT '[]',
				window_start_at DATETIME NOT NULL,
				window_end_at DATETIME NULL,
				grant_id TEXT NOT NULL DEFAULT '',
				created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`CREATE INDEX idx_test_quota_reservations_project_id_state ON test_quota_reservations(project_id, state)`,
			`CREATE INDEX idx_test_quota_reservations_execution_slot ON test_quota_reservations(execution_slot)`,
			sqliteTestQuotaReservationsSlotGuardInsertSQL,
			sqliteTestQuotaReservationsSlotGuardUpdateSQL,
			sqliteTestQuotaReservationsSlotGuardDeleteSQL,
		},
		postgres: []string{
			`CREATE TABLE test_quota_reservations (
				test_id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				execution_slot BIGINT NOT NULL DEFAULT 0 CONSTRAINT test_quota_reservations_execution_slot_nonnegative CHECK (execution_slot >= 0),
				state TEXT NOT NULL CONSTRAINT test_quota_reservations_state_valid CHECK (state IN ('granted', 'active')),
				reserved_vusers BIGINT NOT NULL CONSTRAINT test_quota_reservations_reserved_vusers_nonnegative CHECK (reserved_vusers >= 0),
				pool_id TEXT NOT NULL DEFAULT '',
				recommended_generators_json TEXT NOT NULL DEFAULT '[]',
				window_start_at TIMESTAMPTZ NOT NULL,
				window_end_at TIMESTAMPTZ NULL,
				grant_id TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
				CONSTRAINT "apexload_fk_test_quota_reservations_test_id" FOREIGN KEY ("test_id") REFERENCES "tests" ("id") ON DELETE CASCADE,
				CONSTRAINT "apexload_fk_test_quota_reservations_project_id" FOREIGN KEY ("project_id") REFERENCES "projects" ("id") ON DELETE CASCADE
			)`,
			`CREATE INDEX idx_test_quota_reservations_project_id_state ON test_quota_reservations(project_id, state)`,
			`CREATE INDEX idx_test_quota_reservations_execution_slot ON test_quota_reservations(execution_slot)`,
			postgresTestQuotaReservationsSlotGuardFunctionSQL,
			postgresPinSearchPathStmt(postgresTestQuotaReservationsSlotGuardFunctionName),
			postgresTestQuotaReservationsSlotGuardTriggerSQL,
		},
		dataStep: "backfill active test quota reservations",
		data: func(ctx context.Context, tx schemaMigrationTx) error {
			rows, err := tx.QueryContext(ctx, `SELECT id, project_id, execution_slot, COALESCE(total_vusers, 0),
				COALESCE(groups_json, ''), COALESCE(goal_config_json, ''), COALESCE(traffic_profile_json, ''),
				COALESCE(assignment_json, ''), capacity_window_start_at, capacity_window_end_at, started_at, start_time
				FROM tests
				WHERE placement_state = 'in_window' AND status IN `+loadGenIn)
			if err != nil {
				return fmt.Errorf("select in-window runs for quota backfill: %w", err)
			}
			type backfillRow struct {
				testID         string
				projectID      string
				slot           int
				reservedVUsers int
				poolID         string
				windowStart    time.Time
				windowEnd      *time.Time
			}
			var pending []backfillRow
			for rows.Next() {
				var (
					testID, projectID                      string
					slot, totalVUsers                      int
					groupsJSON, goalJSON, trafficJSON      string
					assignJSON                             string
					winStart, winEnd, startedAt, startTime sql.NullTime
				)
				if err := rows.Scan(&testID, &projectID, &slot, &totalVUsers,
					&groupsJSON, &goalJSON, &trafficJSON, &assignJSON,
					&winStart, &winEnd, &startedAt, &startTime); err != nil {
					_ = rows.Close()
					return err
				}
				reserved, poolID := computeMigrationQuotaCeilingAndPool(totalVUsers, groupsJSON, goalJSON, trafficJSON, assignJSON)
				ws := time.Now().UTC()
				switch {
				case winStart.Valid && !winStart.Time.IsZero():
					ws = winStart.Time.UTC()
				case startedAt.Valid && !startedAt.Time.IsZero():
					ws = startedAt.Time.UTC()
				case startTime.Valid && !startTime.Time.IsZero():
					ws = startTime.Time.UTC()
				}
				var we *time.Time
				if winEnd.Valid && !winEnd.Time.IsZero() {
					t := winEnd.Time.UTC()
					we = &t
				}
				pending = append(pending, backfillRow{
					testID:         testID,
					projectID:      projectID,
					slot:           max(0, slot),
					reservedVUsers: reserved,
					poolID:         poolID,
					windowStart:    ws,
					windowEnd:      we,
				})
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			if err := rows.Close(); err != nil {
				return err
			}
			if len(pending) == 0 {
				return nil
			}
			updateStmt := `UPDATE tests SET reserved_vusers = ? WHERE id = ?`
			insertStmt := `INSERT INTO test_quota_reservations (test_id, project_id, execution_slot, state, reserved_vusers, pool_id, recommended_generators_json, window_start_at, window_end_at, grant_id) VALUES (?, ?, ?, 'active', ?, ?, '[]', ?, ?, '')`
			if tx.Dialect() == storeDialectPostgres {
				updateStmt = `UPDATE tests SET reserved_vusers = $1 WHERE id = $2`
				insertStmt = `INSERT INTO test_quota_reservations (test_id, project_id, execution_slot, state, reserved_vusers, pool_id, recommended_generators_json, window_start_at, window_end_at, grant_id) VALUES ($1, $2, $3, 'active', $4, $5, '[]', $6, $7, '')`
			}
			for _, item := range pending {
				if _, err := tx.ExecContext(ctx, updateStmt, item.reservedVUsers, item.testID); err != nil {
					return fmt.Errorf("update tests.reserved_vusers for %s: %w", item.testID, err)
				}
				if _, err := tx.ExecContext(ctx, insertStmt, item.testID, item.projectID, item.slot, item.reservedVUsers, item.poolID, item.windowStart, item.windowEnd); err != nil {
					return fmt.Errorf("insert test_quota_reservations for %s: %w", item.testID, err)
				}
			}
			return nil
		},
	}
}

func computeMigrationQuotaCeilingAndPool(totalVUsers int, groupsJSON, goalJSON, trafficJSON, assignJSON string) (int, string) {
	var assign struct {
		PoolID              string `json:"pool_id"`
		RecoverySpareVUsers int    `json:"recovery_spare_vusers"`
	}
	if strings.TrimSpace(assignJSON) != "" && strings.TrimSpace(assignJSON) != "null" {
		_ = json.Unmarshal([]byte(assignJSON), &assign)
	}
	type stageSpec struct {
		TargetVUsers int `json:"target_vusers"`
	}
	var groups []struct {
		VUsers int         `json:"vusers"`
		Role   string      `json:"role"`
		Stages []stageSpec `json:"stages"`
	}
	if strings.TrimSpace(groupsJSON) != "" && strings.TrimSpace(groupsJSON) != "null" {
		_ = json.Unmarshal([]byte(groupsJSON), &groups)
	}
	groupBasePeak := 0
	observerPeak := 0
	for _, g := range groups {
		gPeak := max(0, g.VUsers)
		for _, st := range g.Stages {
			gPeak = max(gPeak, max(0, st.TargetVUsers))
		}
		groupBasePeak += gPeak
		if strings.EqualFold(strings.TrimSpace(g.Role), "observer") {
			observerPeak += gPeak
		}
	}
	var goal struct {
		MaxVUsers *int `json:"max_vusers"`
	}
	goalPeak := 0
	if strings.TrimSpace(goalJSON) != "" && strings.TrimSpace(goalJSON) != "null" {
		if err := json.Unmarshal([]byte(goalJSON), &goal); err == nil && goal.MaxVUsers != nil && *goal.MaxVUsers > 0 {
			goalPeak = *goal.MaxVUsers + observerPeak
		}
	}
	var traffic struct {
		Phases []stageSpec `json:"phases"`
		Stages []stageSpec `json:"stages"`
	}
	trafficPeak := 0
	if strings.TrimSpace(trafficJSON) != "" && strings.TrimSpace(trafficJSON) != "null" {
		if err := json.Unmarshal([]byte(trafficJSON), &traffic); err == nil {
			for _, p := range slices.Concat(traffic.Phases, traffic.Stages) {
				trafficPeak = max(trafficPeak, max(0, p.TargetVUsers))
			}
		}
	}
	peak := max(max(0, totalVUsers), max(max(groupBasePeak, goalPeak), trafficPeak))
	return peak + max(0, assign.RecoverySpareVUsers), strings.TrimSpace(assign.PoolID)
}

// fleetPoolsAndTargetsExecutionSlotMigration (109) binds fleet pools and
// execution targets to a controller execution slot for generator fleet
// partitioning (WP3.4).
func fleetPoolsAndTargetsExecutionSlotMigration() schemaMigration {
	return schemaMigration{
		version: 109,
		name:    fleetPoolsAndTargetsExecutionSlotMigrationName,
		sqlite: []string{
			`ALTER TABLE fleet_pools ADD COLUMN execution_slot INTEGER NOT NULL DEFAULT 0 CHECK (execution_slot >= 0)`,
			`CREATE INDEX idx_fleet_pools_execution_slot ON fleet_pools(execution_slot)`,
			sqliteFleetPoolsSlotGuardInsertSQL,
			sqliteFleetPoolsSlotGuardUpdateSQL,
			sqliteFleetPoolsSlotGuardDeleteSQL,
			`ALTER TABLE execution_targets ADD COLUMN execution_slot INTEGER NOT NULL DEFAULT 0 CHECK (execution_slot >= 0)`,
			`CREATE INDEX idx_execution_targets_execution_slot ON execution_targets(execution_slot)`,
			sqliteExecutionTargetsSlotGuardInsertSQL,
			sqliteExecutionTargetsSlotGuardUpdateSQL,
			sqliteExecutionTargetsSlotGuardDeleteSQL,
		},
		postgres: []string{
			`ALTER TABLE fleet_pools ADD COLUMN execution_slot BIGINT NOT NULL DEFAULT 0 CONSTRAINT fleet_pools_execution_slot_nonnegative CHECK (execution_slot >= 0)`,
			`CREATE INDEX idx_fleet_pools_execution_slot ON fleet_pools(execution_slot)`,
			postgresFleetPoolsSlotGuardFunctionSQL,
			postgresPinSearchPathStmt(postgresFleetPoolsSlotGuardFunctionName),
			postgresFleetPoolsSlotGuardTriggerSQL,
			`ALTER TABLE execution_targets ADD COLUMN execution_slot BIGINT NOT NULL DEFAULT 0 CONSTRAINT execution_targets_execution_slot_nonnegative CHECK (execution_slot >= 0)`,
			`CREATE INDEX idx_execution_targets_execution_slot ON execution_targets(execution_slot)`,
			postgresExecutionTargetsSlotGuardFunctionSQL,
			postgresPinSearchPathStmt(postgresExecutionTargetsSlotGuardFunctionName),
			postgresExecutionTargetsSlotGuardTriggerSQL,
			postgresLeaseSlotGuardV109FunctionSQL,
			postgresPinSearchPathStmt(postgresLeaseSlotGuardFunctionName),
		},
	}
}

// capacityIntentsExecutionSlotMigration (110) partitions provisioning requests
// and capacity instance intents by owning controller execution slot (WP3.3).
func capacityIntentsExecutionSlotMigration() schemaMigration {
	return schemaMigration{
		version: 110,
		name:    capacityIntentsExecutionSlotMigrationName,
		sqlite: []string{
			`ALTER TABLE provisioning_requests ADD COLUMN execution_slot INTEGER NOT NULL DEFAULT 0 CHECK (execution_slot >= 0)`,
			`CREATE INDEX idx_provisioning_requests_execution_slot ON provisioning_requests(execution_slot)`,
			sqliteProvisioningRequestsSlotGuardInsertSQL,
			sqliteProvisioningRequestsSlotGuardUpdateSQL,
			sqliteProvisioningRequestsSlotGuardDeleteSQL,
			`ALTER TABLE capacity_instance_intents ADD COLUMN execution_slot INTEGER NOT NULL DEFAULT 0 CHECK (execution_slot >= 0)`,
			`CREATE INDEX idx_capacity_instance_intents_execution_slot ON capacity_instance_intents(execution_slot)`,
			sqliteCapacityInstanceIntentsSlotGuardInsertSQL,
			sqliteCapacityInstanceIntentsSlotGuardUpdateSQL,
			sqliteCapacityInstanceIntentsSlotGuardDeleteSQL,
		},
		postgres: []string{
			`ALTER TABLE provisioning_requests ADD COLUMN execution_slot BIGINT NOT NULL DEFAULT 0 CONSTRAINT provisioning_requests_execution_slot_nonnegative CHECK (execution_slot >= 0)`,
			`CREATE INDEX idx_provisioning_requests_execution_slot ON provisioning_requests(execution_slot)`,
			postgresProvisioningRequestsSlotGuardFunctionSQL,
			postgresPinSearchPathStmt(postgresProvisioningRequestsSlotGuardFunctionName),
			postgresProvisioningRequestsSlotGuardTriggerSQL,
			`ALTER TABLE capacity_instance_intents ADD COLUMN execution_slot BIGINT NOT NULL DEFAULT 0 CONSTRAINT capacity_instance_intents_execution_slot_nonnegative CHECK (execution_slot >= 0)`,
			`CREATE INDEX idx_capacity_instance_intents_execution_slot ON capacity_instance_intents(execution_slot)`,
			postgresCapacityInstanceIntentsSlotGuardFunctionSQL,
			postgresPinSearchPathStmt(postgresCapacityInstanceIntentsSlotGuardFunctionName),
			postgresCapacityInstanceIntentsSlotGuardTriggerSQL,
			postgresLeaseSlotGuardV110FunctionSQL,
			postgresPinSearchPathStmt(postgresLeaseSlotGuardFunctionName),
		},
	}
}
