package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Run-once migration runner (data-model remediation WP3.2).
//
// After the fresh baseline (version 100) the schema changes only through
// schemaMigrations: an append-only list of migrations numbered from 101, each
// with explicit SQLite and PostgreSQL statements (sent exactly as written, no
// placeholder or dialect rewriting), an optional named Go data step, and a
// fingerprint over its own content. A database whose ledger is the baseline
// plus a strict prefix of the registry has pending migrations: init() runs
// each pending one, in order, in a transaction of its own under the
// database's write lock (statements, then the data step, then its ledger
// row, then commit), inspecting the database again once it holds the lock.
// A failure rolls that migration back, leaves the ledger as it was and fails
// the start, naming the migration and the failing statement.
//
// The baseline is sealed (WP3.7, TestBaselineFingerprintIsFrozen): every
// schema change from now on is a migration here, from version 101, and an
// installed database is upgraded by running the pending ones.
//
// The runner does not classify statements, defer constraints or back
// anything up. The author of a migration handles existing rows: a new
// constraint on a populated table ships with a data step that makes the rows
// valid, or it fails the start. An index a migration adds is an ordinary
// statement in its transaction.
//
// Added with the first real migration (deferred, not built): SQLite table
// rebuilds (foreign keys off, legacy ALTER TABLE, re-creating the rebuilt
// table's indexes and triggers, foreign key checks), retiring declared
// objects and a declared schema as of each version, statement-level
// validation (drops, renames, multi-statement strings), migration-declared
// functions, triggers and online indexes (and the online builder's part in
// them), and checks of names a migration creates against an existing
// database. Repair mode and the drift report cover the baseline only.

// schemaMigration is one entry of the registry.
type schemaMigration struct {
	version int
	name    string
	// sqlite and postgres are the dialects' statements, run in order and as
	// written. Either may be empty when the change does not apply there.
	sqlite   []string
	postgres []string
	// data is the optional data step; dataStep names it (it is part of the
	// fingerprint, and required when data is set).
	data     func(ctx context.Context, tx schemaMigrationTx) error
	dataStep string
}

func (m schemaMigration) statements(dialect storeDialect) []string {
	if dialect == storeDialectPostgres {
		return m.postgres
	}
	return m.sqlite
}

// schemaMigrationTx is the transaction a migration's data step runs in.
// Statements are sent as written: write each dialect's SQL (Dialect says
// which) with its own placeholders ($1 on PostgreSQL, ? on SQLite).
type schemaMigrationTx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	Dialect() storeDialect
}

type migrationTx struct {
	runner  statementRunner
	dialect storeDialect
}

func (tx migrationTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return observedExecContext(ctx, tx.runner, tx.dialect, query, args...)
}

func (tx migrationTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return observedQueryContext(ctx, tx.runner, tx.dialect, query, args...)
}

func (tx migrationTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return observedQueryRowContext(ctx, tx.runner, tx.dialect, query, args...)
}

func (tx migrationTx) Dialect() storeDialect { return tx.dialect }

// schemaMigrations is the registry. Append only: a migration that shipped is
// never edited, reordered or removed (TestSchemaMigrationFingerprintsMatch
// pins each one's fingerprints). The baseline is sealed (WP3.7), so every
// schema change is appended here.
var schemaMigrations = []schemaMigration{
	scriptDebugRunsMigration(),
	archiveCollectionReplacedSourcesMigration(),
	controllerInstancesMigration(),
	testsExecutionSlotMigration(),
	slotAwareOwnershipGuardsMigration(),
	replaySessionLeasesExecutionSlotMigration(),
	retireScenarioDataPoolBindingsMigration(),
	testsPlacementAndGrantMigration(),
	testQuotaReservationsMigration(),
	fleetPoolsAndTargetsExecutionSlotMigration(),
	capacityIntentsExecutionSlotMigration(),
	controllerScaleStateMigration(),
	reportDefinitionsMigration(),
	scaleoutPhase5HardeningMigration(),
	scaleoutSlotGuardAndScaleRevisionMigration(),
	reportAutoOutputsMigration(),
	archiveCollectionSourceProcessesMigration(),
	scaleoutBackfilledQuotaResizeMigration(),
	scaleoutSlotGuardResetMigration(),
	scaleoutSlotGuardCostMigration(),
	testsStopAtMigration(),
	confluenceDataCenterMigration(),
	intervalDeviceMetricsMigration(),
	rcaHypothesisIndexMigration(),
	rcaVerdictsMigration(),
	checkSummaryAnalysisMigration(),
}

// retireScenarioDataPoolBindingsMigration (107) deletes every scenario data
// binding. Scenario-level bindings are retired: scripts link their own data,
// and plan entries and runs carry their own bindings. The table, its sealed
// triggers and its content-revision tracking stay; deleting a row fires them,
// so each affected scenario's content revision advances.
func retireScenarioDataPoolBindingsMigration() schemaMigration {
	return schemaMigration{
		version:  107,
		name:     "retire-scenario-data-pool-bindings",
		sqlite:   []string{`DELETE FROM scenario_data_pool_bindings`},
		postgres: []string{`DELETE FROM scenario_data_pool_bindings`},
	}
}

// scriptDebugRunsMigration (101) adds saved debug runs (single-user and
// multi-VUser evidence snapshots) and their four lookup/retention indexes.
func scriptDebugRunsMigration() schemaMigration {
	return schemaMigration{
		version: 101,
		name:    "script-debug-runs",
		sqlite: []string{
			`CREATE TABLE script_debug_runs (
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				script_id TEXT NOT NULL REFERENCES scripts(id) ON DELETE CASCADE,
				source_session_id TEXT NOT NULL,
				name TEXT NOT NULL,
				note TEXT NOT NULL DEFAULT '',
				mode TEXT NOT NULL,
				outcome TEXT NOT NULL,
				protocol TEXT NOT NULL DEFAULT '',
				script_content_revision TEXT NOT NULL DEFAULT '',
				script_content_hash TEXT NOT NULL DEFAULT '',
				vusers INTEGER NOT NULL DEFAULT 1,
				stop_mode TEXT NOT NULL DEFAULT '',
				iterations INTEGER NOT NULL DEFAULT 0,
				duration_ms INTEGER NOT NULL DEFAULT 0,
				started_at DATETIME NOT NULL,
				completed_at DATETIME NOT NULL,
				header_json TEXT NOT NULL,
				config_json TEXT NOT NULL DEFAULT '{}',
				summary_json TEXT NOT NULL DEFAULT '',
				evidence_json TEXT NOT NULL,
				client_context_json TEXT NOT NULL DEFAULT '{}',
				evidence_bytes INTEGER NOT NULL DEFAULT 0,
				created_by TEXT NOT NULL DEFAULT '',
				created_at DATETIME NOT NULL,
				expires_at DATETIME NOT NULL
			)`,
			`CREATE INDEX idx_script_debug_runs_project_id ON script_debug_runs(project_id)`,
			`CREATE UNIQUE INDEX idx_script_debug_runs_source_session_id ON script_debug_runs(source_session_id)`,
			`CREATE INDEX idx_script_debug_runs_script_id_created_at ON script_debug_runs(script_id, created_at)`,
			`CREATE INDEX idx_script_debug_runs_expires_at ON script_debug_runs(expires_at)`,
		},
		postgres: []string{
			`CREATE TABLE script_debug_runs (
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				script_id TEXT NOT NULL,
				source_session_id TEXT NOT NULL,
				name TEXT NOT NULL,
				note TEXT NOT NULL DEFAULT '',
				mode TEXT NOT NULL,
				outcome TEXT NOT NULL,
				protocol TEXT NOT NULL DEFAULT '',
				script_content_revision TEXT NOT NULL DEFAULT '',
				script_content_hash TEXT NOT NULL DEFAULT '',
				vusers BIGINT NOT NULL DEFAULT 1,
				stop_mode TEXT NOT NULL DEFAULT '',
				iterations BIGINT NOT NULL DEFAULT 0,
				duration_ms BIGINT NOT NULL DEFAULT 0,
				started_at TIMESTAMPTZ NOT NULL,
				completed_at TIMESTAMPTZ NOT NULL,
				header_json TEXT NOT NULL,
				config_json TEXT NOT NULL DEFAULT '{}',
				summary_json TEXT NOT NULL DEFAULT '',
				evidence_json TEXT NOT NULL,
				client_context_json TEXT NOT NULL DEFAULT '{}',
				evidence_bytes BIGINT NOT NULL DEFAULT 0,
				created_by TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL,
				expires_at TIMESTAMPTZ NOT NULL,
				CONSTRAINT "apexload_fk_script_debug_runs_project_id" FOREIGN KEY ("project_id") REFERENCES "projects" ("id") ON DELETE CASCADE,
				CONSTRAINT "apexload_fk_script_debug_runs_script_id" FOREIGN KEY ("script_id") REFERENCES "scripts" ("id") ON DELETE CASCADE
			)`,
			`CREATE INDEX idx_script_debug_runs_project_id ON script_debug_runs(project_id)`,
			`CREATE UNIQUE INDEX idx_script_debug_runs_source_session_id ON script_debug_runs(source_session_id)`,
			`CREATE INDEX idx_script_debug_runs_script_id_created_at ON script_debug_runs(script_id, created_at)`,
			`CREATE INDEX idx_script_debug_runs_expires_at ON script_debug_runs(expires_at)`,
		},
	}
}

// archiveCollectionReplacedSourcesMigration (102) records, with a run's
// archive collection intent, the generators the run fenced and replaced
// (HA-17), so a collection retry does not require them either. NULL (every
// row written before it) means no replaced generator is known.
func archiveCollectionReplacedSourcesMigration() schemaMigration {
	return schemaMigration{
		version: 102,
		name:    "archive-collection-replaced-sources",
		sqlite: []string{
			`ALTER TABLE run_archive_collection_intents ADD COLUMN replaced_sources_json TEXT`,
		},
		postgres: []string{
			`ALTER TABLE run_archive_collection_intents ADD COLUMN replaced_sources_json TEXT`,
		},
	}
}

// controllerInstancesMigration (103) adds the live controller instance
// registry table used to publish instance health, role state, and load across
// multi-controller deployments.
func controllerInstancesMigration() schemaMigration {
	return schemaMigration{
		version: 103,
		name:    "controller-instances",
		sqlite: []string{
			`CREATE TABLE controller_instances (
				id TEXT PRIMARY KEY,
				process_nonce TEXT NOT NULL,
				internal_addr TEXT NOT NULL DEFAULT '',
				build_version TEXT NOT NULL DEFAULT '',
				build_commit TEXT NOT NULL DEFAULT '',
				execution_slot INTEGER,
				state TEXT NOT NULL DEFAULT 'standby',
				wrapping_key_status TEXT NOT NULL DEFAULT 'unconfigured',
				load_score_milli INTEGER NOT NULL DEFAULT 0,
				load_components_json TEXT NOT NULL DEFAULT '{}',
				started_at DATETIME NOT NULL,
				heartbeat_at DATETIME NOT NULL,
				expires_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL
			)`,
			`CREATE INDEX idx_controller_instances_expires_at ON controller_instances(expires_at)`,
		},
		postgres: []string{
			`CREATE TABLE controller_instances (
				id TEXT PRIMARY KEY,
				process_nonce TEXT NOT NULL,
				internal_addr TEXT NOT NULL DEFAULT '',
				build_version TEXT NOT NULL DEFAULT '',
				build_commit TEXT NOT NULL DEFAULT '',
				execution_slot BIGINT,
				state TEXT NOT NULL DEFAULT 'standby',
				wrapping_key_status TEXT NOT NULL DEFAULT 'unconfigured',
				load_score_milli BIGINT NOT NULL DEFAULT 0,
				load_components_json TEXT NOT NULL DEFAULT '{}',
				started_at TIMESTAMPTZ NOT NULL,
				heartbeat_at TIMESTAMPTZ NOT NULL,
				expires_at TIMESTAMPTZ NOT NULL,
				updated_at TIMESTAMPTZ NOT NULL
			)`,
			`CREATE INDEX idx_controller_instances_expires_at ON controller_instances(expires_at)`,
		},
	}
}

const slotAwareOwnershipGuardsMigrationName = "slot-aware-ownership-guards"

// testsExecutionSlotMigration (104) adds the execution_slot ownership column to
// tests. Existing rows default to slot 0 (primary/default controller ownership).
func testsExecutionSlotMigration() schemaMigration {
	return schemaMigration{
		version: 104,
		name:    "tests-execution-slot",
		sqlite: []string{
			`ALTER TABLE tests ADD COLUMN execution_slot INTEGER NOT NULL DEFAULT 0 CHECK (execution_slot >= 0)`,
		},
		postgres: []string{
			`ALTER TABLE tests ADD COLUMN execution_slot BIGINT NOT NULL DEFAULT 0 CONSTRAINT tests_execution_slot_nonnegative CHECK (execution_slot >= 0)`,
		},
	}
}

const (
	postgresTestsSlotGuardFunctionName     = "apexload_guard_tests_slot"
	postgresTestsSlotGuardTriggerName      = "apexload_tests_slot_guard"
	postgresLeaseSlotGuardFunctionName     = "apexload_guard_scheduler_leases_slot_aware"
	postgresLeaseSlotGuardTriggerName      = "apexload_scheduler_leases_slot_guard"
	postgresLeaseSlotAfterGuardTriggerName = "apexload_scheduler_leases_slot_after_guard"

	sqliteTestsSlotGuardInsertTriggerName = "apexload_tests_slot_guard_insert"
	sqliteTestsSlotGuardUpdateTriggerName = "apexload_tests_slot_guard_update"
	sqliteTestsSlotGuardDeleteTriggerName = "apexload_tests_slot_guard_delete"
	sqliteLeaseSlotGuardInsertTriggerName = "apexload_scheduler_leases_slot_guard_insert"
	sqliteLeaseSlotGuardUpdateTriggerName = "apexload_scheduler_leases_slot_guard_update"

	postgresTestsSlotGuardFunctionSQL = `CREATE OR REPLACE FUNCTION apexload_guard_tests_slot()
		RETURNS TRIGGER AS $body$
		BEGIN
			IF ((TG_OP <> 'DELETE' AND NEW.execution_slot <> 0) OR (TG_OP <> 'INSERT' AND OLD.execution_slot <> 0))
				AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
				RAISE EXCEPTION 'tests row % on execution_slot % requires a slot-aware controller build',
					CASE WHEN TG_OP <> 'DELETE' THEN NEW.id ELSE OLD.id END,
					CASE WHEN TG_OP <> 'DELETE' AND NEW.execution_slot <> 0 THEN NEW.execution_slot ELSE OLD.execution_slot END;
			END IF;
			IF TG_OP = 'DELETE' THEN
				RETURN OLD;
			END IF;
			RETURN NEW;
		END;
		$body$ LANGUAGE plpgsql`

	postgresTestsSlotGuardTriggerSQL = `CREATE TRIGGER apexload_tests_slot_guard
		BEFORE INSERT OR UPDATE OR DELETE ON tests
		FOR EACH ROW EXECUTE FUNCTION apexload_guard_tests_slot()`

	postgresLeaseSlotGuardFunctionSQL = `CREATE OR REPLACE FUNCTION apexload_guard_scheduler_leases_slot_aware()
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
					WHERE execution_slot >= 1
					  AND (status IS NULL OR status NOT IN ('COMPLETE', 'FAILED', 'ABORTED'))
				) OR EXISTS (
					SELECT 1 FROM tests t
					WHERE t.execution_slot >= 1
					  AND (
						EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = t.id)
						OR EXISTS (SELECT 1 FROM archive_refresh_jobs r WHERE r.test_id = t.id)
						OR EXISTS (
							SELECT 1 FROM run_archive_collection_intents c
							WHERE c.test_id = t.id
							  AND c.project_id = t.project_id
							  AND c.test_start_time = t.start_time
							  AND c.resolved = 0
							  AND c.exhausted = 0
						)
					  )
				) THEN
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

	postgresLeaseSlotGuardTriggerSQL = `CREATE TRIGGER apexload_scheduler_leases_slot_guard
		BEFORE INSERT OR UPDATE ON scheduler_leases
		FOR EACH ROW EXECUTE FUNCTION apexload_guard_scheduler_leases_slot_aware()`

	postgresLeaseSlotAfterGuardTriggerSQL = `CREATE TRIGGER apexload_scheduler_leases_slot_after_guard
		AFTER INSERT OR UPDATE ON scheduler_leases
		FOR EACH ROW EXECUTE FUNCTION apexload_guard_scheduler_leases_slot_aware()`

	sqliteTestsSlotGuardInsertTriggerSQL = `CREATE TRIGGER apexload_tests_slot_guard_insert BEFORE INSERT ON tests WHEN NEW.execution_slot <> 0 BEGIN SELECT RAISE(ABORT, 'multi-controller execution slots require PostgreSQL'); END`
	sqliteTestsSlotGuardUpdateTriggerSQL = `CREATE TRIGGER apexload_tests_slot_guard_update BEFORE UPDATE ON tests WHEN NEW.execution_slot <> 0 OR OLD.execution_slot <> 0 BEGIN SELECT RAISE(ABORT, 'multi-controller execution slots require PostgreSQL'); END`
	sqliteTestsSlotGuardDeleteTriggerSQL = `CREATE TRIGGER apexload_tests_slot_guard_delete BEFORE DELETE ON tests WHEN OLD.execution_slot <> 0 BEGIN SELECT RAISE(ABORT, 'multi-controller execution slots require PostgreSQL'); END`
	sqliteLeaseSlotGuardInsertTriggerSQL = `CREATE TRIGGER apexload_scheduler_leases_slot_guard_insert BEFORE INSERT ON scheduler_leases WHEN NEW.name GLOB 'controller-execution-slot-*' BEGIN SELECT RAISE(ABORT, 'worker execution slots require PostgreSQL'); END`
	sqliteLeaseSlotGuardUpdateTriggerSQL = `CREATE TRIGGER apexload_scheduler_leases_slot_guard_update BEFORE UPDATE ON scheduler_leases WHEN NEW.name GLOB 'controller-execution-slot-*' BEGIN SELECT RAISE(ABORT, 'worker execution slots require PostgreSQL'); END`

	replaySessionLeasesExecutionSlotMigrationName = "replay-session-leases-execution-slot"

	postgresReplaySessionSlotGuardFunctionName = "apexload_guard_replay_session_leases_slot"
	postgresReplaySessionSlotGuardTriggerName  = "apexload_replay_session_leases_slot_guard"

	sqliteReplaySessionSlotGuardInsertTriggerName = "apexload_replay_session_leases_slot_guard_insert"
	sqliteReplaySessionSlotGuardUpdateTriggerName = "apexload_replay_session_leases_slot_guard_update"
	sqliteReplaySessionSlotGuardDeleteTriggerName = "apexload_replay_session_leases_slot_guard_delete"

	postgresReplaySessionSlotGuardFunctionSQL = `CREATE OR REPLACE FUNCTION apexload_guard_replay_session_leases_slot()
		RETURNS TRIGGER AS $body$
		BEGIN
			IF ((TG_OP <> 'DELETE' AND NEW.execution_slot <> 0) OR (TG_OP <> 'INSERT' AND OLD.execution_slot <> 0))
				AND COALESCE(current_setting('apexload.slot_aware', true), '') <> '1' THEN
				RAISE EXCEPTION 'replay_session_leases row % on execution_slot % requires a slot-aware controller build',
					CASE WHEN TG_OP <> 'DELETE' THEN NEW.session_id ELSE OLD.session_id END,
					CASE WHEN TG_OP <> 'DELETE' AND NEW.execution_slot <> 0 THEN NEW.execution_slot ELSE OLD.execution_slot END;
			END IF;
			IF TG_OP = 'DELETE' THEN
				RETURN OLD;
			END IF;
			RETURN NEW;
		END;
		$body$ LANGUAGE plpgsql`

	postgresReplaySessionSlotGuardTriggerSQL = `CREATE TRIGGER apexload_replay_session_leases_slot_guard
		BEFORE INSERT OR UPDATE OR DELETE ON replay_session_leases
		FOR EACH ROW EXECUTE FUNCTION apexload_guard_replay_session_leases_slot()`

	postgresLeaseSlotGuardV106FunctionSQL = `CREATE OR REPLACE FUNCTION apexload_guard_scheduler_leases_slot_aware()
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
					WHERE execution_slot >= 1
					  AND (status IS NULL OR status NOT IN ('COMPLETE', 'FAILED', 'ABORTED'))
				) OR EXISTS (
					SELECT 1 FROM replay_session_leases
					WHERE execution_slot >= 1
					  AND state = 'active'
					  AND expires_at > clock_timestamp()
				) OR EXISTS (
					SELECT 1 FROM tests t
					WHERE t.execution_slot >= 1
					  AND (
						EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = t.id)
						OR EXISTS (SELECT 1 FROM archive_refresh_jobs r WHERE r.test_id = t.id)
						OR EXISTS (
							SELECT 1 FROM run_archive_collection_intents c
							WHERE c.test_id = t.id
							  AND c.project_id = t.project_id
							  AND c.test_start_time = t.start_time
							  AND c.resolved = 0
							  AND c.exhausted = 0
						)
					  )
				) THEN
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

	sqliteReplaySessionSlotGuardInsertTriggerSQL = `CREATE TRIGGER apexload_replay_session_leases_slot_guard_insert BEFORE INSERT ON replay_session_leases WHEN NEW.execution_slot <> 0 BEGIN SELECT RAISE(ABORT, 'worker-slot interactive sessions require PostgreSQL'); END`
	sqliteReplaySessionSlotGuardUpdateTriggerSQL = `CREATE TRIGGER apexload_replay_session_leases_slot_guard_update BEFORE UPDATE ON replay_session_leases WHEN NEW.execution_slot <> 0 OR OLD.execution_slot <> 0 BEGIN SELECT RAISE(ABORT, 'worker-slot interactive sessions require PostgreSQL'); END`
	sqliteReplaySessionSlotGuardDeleteTriggerSQL = `CREATE TRIGGER apexload_replay_session_leases_slot_guard_delete BEFORE DELETE ON replay_session_leases WHEN OLD.execution_slot <> 0 BEGIN SELECT RAISE(ABORT, 'worker-slot interactive sessions require PostgreSQL'); END`
)

// replaySessionLeasesExecutionSlotMigration (106) tracks the hosting
// controller execution_slot and lease owner on replay_session_leases and
// extends slot-aware database guards to cover worker-hosted sessions.
func replaySessionLeasesExecutionSlotMigration() schemaMigration {
	return schemaMigration{
		version: 106,
		name:    replaySessionLeasesExecutionSlotMigrationName,
		sqlite: []string{
			`ALTER TABLE replay_session_leases ADD COLUMN execution_slot INTEGER NOT NULL DEFAULT 0 CHECK (execution_slot >= 0)`,
			`ALTER TABLE replay_session_leases ADD COLUMN execution_lease_owner TEXT NOT NULL DEFAULT ''`,
			`CREATE INDEX idx_replay_session_leases_execution_slot_expires_at ON replay_session_leases(execution_slot, expires_at)`,
			sqliteReplaySessionSlotGuardInsertTriggerSQL,
			sqliteReplaySessionSlotGuardUpdateTriggerSQL,
			sqliteReplaySessionSlotGuardDeleteTriggerSQL,
		},
		postgres: []string{
			`ALTER TABLE replay_session_leases ADD COLUMN execution_slot BIGINT NOT NULL DEFAULT 0 CONSTRAINT replay_session_leases_execution_slot_nonnegative CHECK (execution_slot >= 0)`,
			`ALTER TABLE replay_session_leases ADD COLUMN execution_lease_owner TEXT NOT NULL DEFAULT ''`,
			`CREATE INDEX idx_replay_session_leases_execution_slot_expires_at ON replay_session_leases(execution_slot, expires_at)`,
			postgresReplaySessionSlotGuardFunctionSQL,
			`DO $$ BEGIN EXECUTE format('ALTER FUNCTION %I.` + postgresReplaySessionSlotGuardFunctionName + `() SET search_path = %I, pg_temp', current_schema(), current_schema()); END $$`,
			postgresReplaySessionSlotGuardTriggerSQL,
			postgresLeaseSlotGuardV106FunctionSQL,
			`DO $$ BEGIN EXECUTE format('ALTER FUNCTION %I.` + postgresLeaseSlotGuardFunctionName + `() SET search_path = %I, pg_temp', current_schema(), current_schema()); END $$`,
		},
	}
}

// slotAwareOwnershipGuardsMigration (105) installs scheduler_leases.slot_aware
// and database-enforced triggers that block older non-slot-aware controller builds
// from writing worker-owned test rows or acquiring slot 0 while worker slots or
// worker-owned work remain live. On SQLite, non-zero execution slots are refused.
func slotAwareOwnershipGuardsMigration() schemaMigration {
	return schemaMigration{
		version: 105,
		name:    slotAwareOwnershipGuardsMigrationName,
		sqlite: []string{
			`ALTER TABLE scheduler_leases ADD COLUMN slot_aware INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE scheduler_leases ADD COLUMN worker_lease_until DATETIME`,
			sqliteTestsSlotGuardInsertTriggerSQL,
			sqliteTestsSlotGuardUpdateTriggerSQL,
			sqliteTestsSlotGuardDeleteTriggerSQL,
			sqliteLeaseSlotGuardInsertTriggerSQL,
			sqliteLeaseSlotGuardUpdateTriggerSQL,
		},
		postgres: []string{
			`ALTER TABLE scheduler_leases ADD COLUMN slot_aware BOOLEAN NOT NULL DEFAULT FALSE`,
			`ALTER TABLE scheduler_leases ADD COLUMN worker_lease_until TIMESTAMPTZ`,
			postgresTestsSlotGuardFunctionSQL,
			`DO $$ BEGIN EXECUTE format('ALTER FUNCTION %I.` + postgresTestsSlotGuardFunctionName + `() SET search_path = %I, pg_temp', current_schema(), current_schema()); END $$`,
			postgresTestsSlotGuardTriggerSQL,
			postgresLeaseSlotGuardFunctionSQL,
			`DO $$ BEGIN EXECUTE format('ALTER FUNCTION %I.` + postgresLeaseSlotGuardFunctionName + `() SET search_path = %I, pg_temp', current_schema(), current_schema()); END $$`,
			postgresLeaseSlotGuardTriggerSQL,
			postgresLeaseSlotAfterGuardTriggerSQL,
		},
	}
}

// firstSchemaMigrationVersion is the version of the first migration after
// the baseline.
const firstSchemaMigrationVersion = baselineSchemaVersion + 1

// schemaMigrationFingerprint covers what the migration does on the dialect:
// its version and name, the dialect's statements (whitespace outside
// literals normalised), and the name of its data step.
func schemaMigrationFingerprint(m schemaMigration, dialect storeDialect) string {
	hash := sha256.New()
	write := func(kind, name, statement string) {
		_, _ = fmt.Fprintf(hash, "%s\x00%s\x00%s\x00", kind, name, normalizeFingerprintWhitespace(statement))
	}
	write("migration", fmt.Sprint(m.version), m.name)
	for i, statement := range m.statements(dialect) {
		write("statement", fmt.Sprintf("%06d", i), statement)
	}
	write("data", "", m.dataStep)
	return fmt.Sprintf("%x", hash.Sum(nil))
}

// dataStepWithSQL names a data step together with a digest of the SQL it
// runs. The fingerprint records a data step by its name, not its code, so
// folding the SQL in makes an edit to that SQL change the fingerprint.
func dataStepWithSQL(name string, statements ...string) string {
	hash := sha256.New()
	for _, statement := range statements {
		_, _ = fmt.Fprintf(hash, "%s\x00", normalizeFingerprintWhitespace(statement))
	}
	return fmt.Sprintf("%s (sql %x)", name, hash.Sum(nil)[:8])
}

var migrationNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// validateSchemaMigrations checks the registry: versions from 101 without a
// gap, unique lower-case names, something to do, and a data step with its
// name. A registry that fails it fails every start.
func validateSchemaMigrations(migrations []schemaMigration) error {
	names := map[string]bool{baselineSchemaName: true}
	for i, m := range migrations {
		if want := firstSchemaMigrationVersion + i; m.version != want {
			return fmt.Errorf("schema migration %q has version %d, want %d (versions run from %d without a gap)", m.name, m.version, want, firstSchemaMigrationVersion)
		}
		if !migrationNamePattern.MatchString(m.name) {
			return fmt.Errorf("schema migration %d: name %q is not lower-case words", m.version, m.name)
		}
		if names[m.name] {
			return fmt.Errorf("schema migration %d: name %q is used twice", m.version, m.name)
		}
		names[m.name] = true
		if (m.data == nil) != (m.dataStep == "") {
			return fmt.Errorf("schema migration %d %s: a data step needs a name (dataStep) and a name needs a data step", m.version, m.name)
		}
		if len(m.sqlite)+len(m.postgres) == 0 && m.data == nil {
			return fmt.Errorf("schema migration %d %s: does nothing", m.version, m.name)
		}
	}
	return nil
}

// pendingSchemaMigrations are the registry entries a ledger of applied rows
// lacks; the ledger must already be a prefix of the releases.
func pendingSchemaMigrations(applied int) []schemaMigration {
	done := applied - 1 // the baseline row
	if done < 0 || done >= len(schemaMigrations) {
		return nil
	}
	return append([]schemaMigration(nil), schemaMigrations[done:]...)
}

// migrationTestHook, when set, runs inside each migration's transaction
// before the step it names ("statement N of M", "data", "ledger"); an error
// fails the migration there. Production never sets it.
var migrationTestHook func(version int, step string) error

// runPendingSchemaMigrations applies every pending migration, each in its own
// transaction, until the ledger is at the newest. Each transaction inspects
// the database again once it holds the write lock (SQLite BEGIN IMMEDIATE;
// on PostgreSQL the whole of init() holds the initialization lock): a
// concurrent start may have applied the migration first, or left the
// database in a state to refuse.
func (s *SQLiteStore) runPendingSchemaMigrations() (int, error) {
	if err := validateSchemaMigrations(schemaMigrations); err != nil {
		return 0, err
	}
	count := 0
	for {
		applied, err := s.applyNextSchemaMigration()
		if err != nil {
			return count, err
		}
		if !applied {
			return count, nil
		}
		count++
	}
}

// migrationBusyRetryPause is the pause before a SQLite migration that found
// the database busy tries again (until sqliteStartBusyDeadline).
var migrationBusyRetryPause = 50 * time.Millisecond

// applyNextSchemaMigration applies the first pending migration, if any, and
// reports whether it applied one. On SQLite a database another process keeps
// busy past busy_timeout is tried again until sqliteStartBusyDeadline.
func (s *SQLiteStore) applyNextSchemaMigration() (bool, error) {
	deadline := time.Now().Add(sqliteStartBusyDeadline)
	for {
		var applied bool
		err := s.retrySchemaLockTimeout("schema_migrations", func() error {
			var err error
			applied, err = s.applyNextSchemaMigrationOnce()
			return err
		})
		if err != nil && s.db.dialect == storeDialectSQLite && isSQLiteBusy(err) && time.Now().Before(deadline) {
			time.Sleep(migrationBusyRetryPause)
			continue
		}
		return applied, err
	}
}

func (s *SQLiteStore) applyNextSchemaMigrationOnce() (bool, error) {
	ctx := context.Background()
	build, err := s.beginSchemaWrite(ctx)
	if err != nil {
		if classified := s.classifyMigrationWriteError(err, nil); classified != nil {
			return false, classified
		}
		return false, fmt.Errorf("begin schema migration: %w", err)
	}
	s.db.schemaBuild = build
	s.schemaChanged()
	finished := false
	defer func() {
		s.db.schemaBuild = nil
		if !finished {
			_ = build.rollback()
		}
		s.schemaChanged()
	}()
	start, err := s.inspectSchemaStart()
	if err != nil {
		return false, err
	}
	if start == schemaStartAtBaseline {
		// Nothing left: a concurrent start applied it.
		return false, nil
	}
	pending := s.boot.pendingMigrations
	if len(pending) == 0 {
		return false, fmt.Errorf("schema start state %d has no pending migration", start)
	}
	m := pending[0]
	started := time.Now()
	if err := s.applySchemaMigrationSteps(ctx, build, m); err != nil {
		s.db.schemaBuild = nil
		finished = true
		_ = build.rollback()
		if classified := s.classifyMigrationWriteError(err, &m); classified != nil {
			return false, classified
		}
		return false, fmt.Errorf("schema migration %d (%s) failed and was rolled back; the ledger is unchanged and the start stops here: %w", m.version, m.name, err)
	}
	s.db.schemaBuild = nil
	finished = true
	if err := build.commit(); err != nil {
		if classified := s.classifyMigrationWriteError(err, &m); classified != nil {
			return false, classified
		}
		return false, fmt.Errorf("schema migration %d (%s): commit: %w", m.version, m.name, err)
	}
	// A refusal lists only what is still pending.
	s.boot.pendingMigrations = append([]schemaMigration(nil), pending[1:]...)
	slog.Info("applied schema migration", "version", m.version, "name", m.name, "dialect", s.db.dialect, "took", time.Since(started).Round(time.Millisecond))
	return true, nil
}

// applySchemaMigrationSteps runs one migration inside build: its statements,
// its data step, then its ledger row.
func (s *SQLiteStore) applySchemaMigrationSteps(ctx context.Context, build *schemaBuildTx, m schemaMigration) error {
	dialect := s.db.dialect
	hook := func(step string) error {
		if migrationTestHook != nil {
			return migrationTestHook(m.version, step)
		}
		return nil
	}
	statements := m.statements(dialect)
	for i, statement := range statements {
		label := fmt.Sprintf("statement %d of %d", i+1, len(statements))
		if err := hook(label); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		if _, err := observedExecContext(ctx, build.runner, dialect, statement); err != nil {
			return fmt.Errorf("%s (%s): %w", label, slowQueryStatementPreview(statement), err)
		}
	}
	if m.data != nil {
		if err := hook("data"); err != nil {
			return fmt.Errorf("data step %s: %w", m.dataStep, err)
		}
		if err := m.data(ctx, migrationTx{runner: build.runner, dialect: dialect}); err != nil {
			return fmt.Errorf("data step %s: %w", m.dataStep, err)
		}
	}
	if err := hook("ledger"); err != nil {
		return fmt.Errorf("ledger row: %w", err)
	}
	ledger := `INSERT INTO schema_migrations (version, name, fingerprint, applied_at) VALUES (?, ?, ?, ?)`
	if dialect == storeDialectPostgres {
		ledger = `INSERT INTO schema_migrations (version, name, fingerprint, applied_at) VALUES ($1, $2, $3, $4)`
	}
	if _, err := observedExecContext(ctx, build.runner, dialect, ledger, m.version, m.name, schemaMigrationFingerprint(m, dialect), time.Now().UTC()); err != nil {
		return fmt.Errorf("ledger row: %w", err)
	}
	return nil
}

// classifyMigrationWriteError turns a refused write while migrating into
// what it means, or returns nil for any other error. A store that really may
// not write (SQLITE_READONLY; on PostgreSQL a read-only transaction or
// standby, or a login with no INSERT, UPDATE or DELETE on any table) is
// refused as pending_migrations_read_only. A PostgreSQL login that writes rows
// but may not change the schema (permission denied, 42501: not the owner, no
// CREATE) gets an error naming the missing privilege: it is not read-only.
func (s *SQLiteStore) classifyMigrationWriteError(err error, m *schemaMigration) error {
	if !isReadOnlyStoreError(err) {
		return nil
	}
	var pgErr *pgconn.PgError
	if s.db.dialect == storeDialectPostgres && errors.As(err, &pgErr) && pgErr.Code == "42501" {
		mayWrite, reason, probeErr := s.postgresMayWriteRows()
		if probeErr != nil {
			return fmt.Errorf("schema migration refused a write (%w), and the login's privileges could not be checked: %v", err, probeErr)
		}
		if mayWrite {
			what := "a schema migration"
			if m != nil {
				what = fmt.Sprintf("schema migration %d (%s)", m.version, m.name)
			}
			return fmt.Errorf("%s needs a privilege this login lacks, so it was rolled back and nothing was changed: %w. "+
				"Start once with a login that owns the schema (it applies the pending migrations), then start again with this one", what, err)
		}
		err = fmt.Errorf("%w (%s)", err, reason)
	}
	return s.refusePendingOnReadOnly(err)
}

// postgresMayWriteRows reports whether the PostgreSQL store may write rows:
// not a standby, not a read-only session, and INSERT, UPDATE or DELETE on at
// least one baseline table (the CASE asks only about tables that exist).
// reason says why not; err is a query that failed.
func (s *SQLiteStore) postgresMayWriteRows() (bool, string, error) {
	var standby, readOnly, writes bool
	if err := s.db.QueryRow(`SELECT pg_is_in_recovery(), current_setting('transaction_read_only') = 'on',
		EXISTS (SELECT 1 FROM unnest(string_to_array(?, ',')) AS t
			WHERE CASE WHEN to_regclass(quote_ident(current_schema()) || '.' || quote_ident(t)) IS NULL THEN false
				ELSE has_table_privilege(to_regclass(quote_ident(current_schema()) || '.' || quote_ident(t)), 'INSERT, UPDATE, DELETE') END)`,
		strings.Join(baselineTableNames(storeDialectPostgres), ",")).Scan(&standby, &readOnly, &writes); err != nil {
		return false, "", fmt.Errorf("check the login's privileges: %w", err)
	}
	switch {
	case standby:
		return false, "the server is a standby", nil
	case readOnly:
		return false, "the session is read-only", nil
	case !writes:
		return false, "the login may only read", nil
	}
	return true, "", nil
}

// refusePendingOnReadOnly is the refusal of a database with pending
// migrations that the controller may not change: a read-only file or open,
// or a login that may not write. Nothing was applied.
func (s *SQLiteStore) refusePendingOnReadOnly(cause error) error {
	var names []string
	if s.boot != nil {
		for _, m := range s.boot.pendingMigrations {
			names = append(names, fmt.Sprintf("%d %s", m.version, m.name))
		}
	}
	what := "schema migrations are pending"
	if len(names) > 0 {
		what = fmt.Sprintf("%d schema migrations are pending (%s)", len(names), strings.Join(names, ", "))
	}
	return s.refuseSchemaStart(SchemaRefusalPendingMigrationsReadOnly,
		fmt.Sprintf("%s, and the controller may not apply them: %v", what, cause))
}

// beginSchemaWrite opens a transaction holding the database's write lock,
// like beginBaselineBuild, whose statements run as written (the baseline
// build's strict runner removes IF NOT EXISTS and OR REPLACE; a migration's
// and repair mode's do not).
func (s *SQLiteStore) beginSchemaWrite(ctx context.Context) (*schemaBuildTx, error) {
	build, err := s.beginBaselineBuild(ctx)
	if err != nil {
		return nil, err
	}
	if runner, ok := build.runner.(strictBuildRunner); ok {
		build.runner = runner.statementRunner
	}
	if s.db.dialect == storeDialectPostgres {
		if _, err := observedExecContext(ctx, build.runner, storeDialectPostgres, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
			_ = build.rollback()
			return nil, fmt.Errorf("declare slot awareness in schema write transaction: %w", err)
		}
	}
	return build, nil
}
