package storage

// SQLite store — schema. Split from sqlite.go (same package, behavior-preserving).

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// schemaCreateTableStatements returns every CREATE TABLE statement in dependency
// order. Extracted from init() (rather than an init()-local slice) so the Postgres
// dialect-rewrite guard test can drive the real schema through rewriteSQL — see
// TestPostgresSchemaBooleanColumnsRewriteToBoolean.
func schemaCreateTableStatements() []string {
	return schemaCreateTableStatementsFor(storeDialectSQLite)
}

func schemaCreateTableStatementsFor(dialect storeDialect) []string {
	return append([]string{
		schemaMigrationLedgerDDL,
		`CREATE TABLE IF NOT EXISTS telemetry_notification_publications (
            test_id TEXT PRIMARY KEY REFERENCES tests(id) ON DELETE CASCADE,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            manifest_sha256 TEXT NOT NULL,
            event_id TEXT NOT NULL,
            decision TEXT NOT NULL,
            suppressed_publications INTEGER NOT NULL,
            updated_at DATETIME NOT NULL
        )`,
		`CREATE TABLE IF NOT EXISTS telemetry_notification_events (
 id TEXT PRIMARY KEY,
 test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 format_version INTEGER NOT NULL,
 envelope TEXT NOT NULL,
 created_at DATETIME NOT NULL)`,
		// Per-run report commentary, the run's analyst verdict, once-only
		// notification claims and the RCA automatic-admission retry intent.
		// Each row belongs to one run and goes with it.
		`CREATE TABLE IF NOT EXISTS run_report_annotations (
 test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
 profile TEXT NOT NULL,
 payload_json TEXT NOT NULL,
 updated_at DATETIME NOT NULL,
 updated_by TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(test_id,profile))`,
		`CREATE TABLE IF NOT EXISTS run_report_verdicts (
 test_id TEXT PRIMARY KEY REFERENCES tests(id) ON DELETE CASCADE,
 payload_json TEXT NOT NULL,
 updated_at DATETIME NOT NULL,
 updated_by TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE IF NOT EXISTS run_notification_claims (
 test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
 kind TEXT NOT NULL,
 claimed_at DATETIME NOT NULL,
 marker TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(test_id,kind))`,
		`CREATE TABLE IF NOT EXISTS rca_auto_admissions (
 test_id TEXT PRIMARY KEY REFERENCES tests(id) ON DELETE CASCADE,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 incarnation TEXT NOT NULL,
 start_time DATETIME NOT NULL,
 end_time DATETIME,
 token TEXT NOT NULL,
 version INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS telemetry_notification_deliveries (
 event_id TEXT NOT NULL REFERENCES telemetry_notification_events(id) ON DELETE CASCADE,
 destination TEXT NOT NULL,
 state TEXT NOT NULL,
 attempts INTEGER NOT NULL,
 owner_token TEXT NOT NULL,
 next_attempt DATETIME NOT NULL,
 PRIMARY KEY(event_id,destination))`,

		`CREATE TABLE IF NOT EXISTS prometheus_connections (
 id TEXT PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 name TEXT NOT NULL,revision BIGINT NOT NULL,verified_revision BIGINT NOT NULL DEFAULT 0,
 payload_json TEXT NOT NULL,created_at DATETIME NOT NULL,updated_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS dynatrace_operations (
 id TEXT PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 connection_id TEXT NOT NULL,
 connection_revision BIGINT NOT NULL,
 collector_id TEXT NOT NULL DEFAULT '',
 kind TEXT NOT NULL,
 state TEXT NOT NULL,
 payload_json TEXT NOT NULL,
 result_json TEXT NOT NULL DEFAULT '',
 error TEXT NOT NULL DEFAULT '',
 owner_token TEXT NOT NULL DEFAULT '',
 lease_expires_at DATETIME,
 created_at DATETIME NOT NULL,
 expires_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS dynatrace_scan_reservations (
 job_id TEXT NOT NULL REFERENCES run_monitor_jobs(id) ON DELETE CASCADE,
 attempt_id TEXT NOT NULL,
 reserved_bytes BIGINT NOT NULL,
 consumed_bytes BIGINT NOT NULL DEFAULT 0,
 state TEXT NOT NULL DEFAULT 'pending',
 created_at DATETIME NOT NULL,
 PRIMARY KEY(job_id,attempt_id))`,
		`CREATE TABLE IF NOT EXISTS appdynamics_quota_pools (resource_key TEXT PRIMARY KEY,updated_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS appdynamics_quota_leases (
 resource_key TEXT NOT NULL REFERENCES appdynamics_quota_pools(resource_key) ON DELETE CASCADE,
 executor_id TEXT NOT NULL,expires_at DATETIME NOT NULL,PRIMARY KEY(resource_key,executor_id))`,
		`CREATE TABLE IF NOT EXISTS appdynamics_connections (
 id TEXT PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 name TEXT NOT NULL, revision BIGINT NOT NULL, verified_revision BIGINT NOT NULL DEFAULT 0,
 payload_json TEXT NOT NULL, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS appdynamics_inspections (
 id TEXT PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 connection_id TEXT NOT NULL,connection_revision BIGINT NOT NULL,collector_id TEXT NOT NULL DEFAULT '',provider TEXT NOT NULL DEFAULT 'appdynamics',kind TEXT NOT NULL,state TEXT NOT NULL,payload_json TEXT NOT NULL,result_json TEXT NOT NULL DEFAULT '',error TEXT NOT NULL DEFAULT '',owner_token TEXT NOT NULL DEFAULT '',lease_expires_at DATETIME,created_at DATETIME NOT NULL,expires_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS elastic_inspections (
 id TEXT PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 connection_id TEXT NOT NULL,connection_revision BIGINT NOT NULL,collector_id TEXT NOT NULL DEFAULT '',kind TEXT NOT NULL,state TEXT NOT NULL,payload_json TEXT NOT NULL,result_json TEXT NOT NULL DEFAULT '',cleanup_json TEXT NOT NULL DEFAULT '',error TEXT NOT NULL DEFAULT '',owner_token TEXT NOT NULL DEFAULT '',lease_expires_at DATETIME,created_at DATETIME NOT NULL,expires_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS run_monitor_observation_heads (
 job_id TEXT NOT NULL REFERENCES run_monitor_jobs(id) ON DELETE CASCADE,
 record_key TEXT NOT NULL,
 sequence BIGINT NOT NULL,
 record_index INTEGER NOT NULL,
 record_kind TEXT NOT NULL,
 content_digest TEXT NOT NULL,
 series_key TEXT NOT NULL DEFAULT '',
 diagnostic_kind TEXT NOT NULL DEFAULT '',
 evidence_service TEXT NOT NULL DEFAULT '',
 evidence_severity TEXT NOT NULL DEFAULT '',
 evidence_trace_id TEXT NOT NULL DEFAULT '',
 evidence_time TEXT NOT NULL DEFAULT '',
 record_bytes BIGINT NOT NULL DEFAULT 0,
 PRIMARY KEY(job_id,record_key))`,
		`CREATE TABLE IF NOT EXISTS run_annotations (
            test_id TEXT PRIMARY KEY REFERENCES tests(id) ON DELETE CASCADE,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            revision BIGINT NOT NULL, payload TEXT NOT NULL
        )`,
		`CREATE TABLE IF NOT EXISTS object_activity_events (id TEXT PRIMARY KEY, project_id TEXT NOT NULL, resource_type TEXT NOT NULL, resource_id TEXT NOT NULL, resource_name TEXT NOT NULL, action TEXT NOT NULL, actor_subject TEXT NOT NULL, created_at DATETIME NOT NULL, status TEXT NOT NULL DEFAULT 'success', payload TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS object_archive_states (resource_type TEXT NOT NULL, resource_id TEXT NOT NULL, incarnation TEXT NOT NULL, archived_at DATETIME, restored_at DATETIME, PRIMARY KEY(resource_type, resource_id))`,
		`CREATE TABLE IF NOT EXISTS analysis_cleanup_jobs (
            kind TEXT NOT NULL, project_id TEXT NOT NULL, resource_id TEXT NOT NULL,
            not_before DATETIME NOT NULL, PRIMARY KEY(kind,resource_id)
        )`,
		`CREATE TABLE IF NOT EXISTS analysis_upload_writers (
            id TEXT PRIMARY KEY, project_id TEXT NOT NULL, import_id TEXT NOT NULL,
            file_id TEXT NOT NULL, chunk_offset BIGINT NOT NULL, payload TEXT NOT NULL
        )`,
		`CREATE TABLE IF NOT EXISTS analysis_attempt_journal (
            id TEXT PRIMARY KEY, project_id TEXT NOT NULL,
            import_id TEXT NOT NULL, payload TEXT NOT NULL
        )`,
		`CREATE TABLE IF NOT EXISTS analysis_definitions (
            id TEXT NOT NULL,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            kind TEXT NOT NULL, revision BIGINT NOT NULL, payload TEXT NOT NULL,
            PRIMARY KEY(id,revision)
        )`,
		`CREATE TABLE IF NOT EXISTS run_monitor_collector_readiness (
            collector_id TEXT PRIMARY KEY REFERENCES monitoring_collectors(id) ON DELETE CASCADE,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            seen_at DATETIME NOT NULL,
            packs TEXT NOT NULL,
            destinations TEXT NOT NULL,
            instance_id TEXT,
            capabilities_json TEXT,
            management_scopes_json TEXT
        )`,
		`CREATE TABLE IF NOT EXISTS preparations (
            id TEXT PRIMARY KEY,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE, revision BIGINT NOT NULL,
            execution_revision TEXT NOT NULL, state TEXT NOT NULL, idempotency_key TEXT NOT NULL,
            owner_fence TEXT NOT NULL, created_at DATETIME NOT NULL, expires_at DATETIME NOT NULL, payload TEXT NOT NULL,
            UNIQUE(test_id, idempotency_key)
        )`,
		`CREATE TABLE IF NOT EXISTS analysis_imports (
            id TEXT PRIMARY KEY,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            revision BIGINT NOT NULL, state TEXT NOT NULL, payload TEXT NOT NULL,
            owner TEXT NOT NULL, lease_expires_at DATETIME NOT NULL
        )`,
		`CREATE TABLE IF NOT EXISTS monitor_collection_leases (
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, source_id TEXT NOT NULL,
 collector_id TEXT NOT NULL, instance_id TEXT NOT NULL, generation BIGINT NOT NULL,
 poll_sequence BIGINT NOT NULL, source_revision BIGINT NOT NULL, scope_hash TEXT NOT NULL, identity_hash TEXT NOT NULL,
 state TEXT NOT NULL, poll_id TEXT NOT NULL, expires_at DATETIME NOT NULL,
 PRIMARY KEY(project_id,source_id)
 )`,
		`CREATE TABLE IF NOT EXISTS monitor_management_polls (
 id TEXT PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, source_id TEXT NOT NULL,
 collector_id TEXT NOT NULL, instance_id TEXT NOT NULL, nonce TEXT NOT NULL,
 generation BIGINT NOT NULL, poll_sequence BIGINT NOT NULL, source_revision BIGINT NOT NULL,
 scope_hash TEXT NOT NULL, identity_hash TEXT NOT NULL, state TEXT NOT NULL,
 created_at DATETIME NOT NULL, deadline DATETIME NOT NULL, core_digest TEXT, payload TEXT NOT NULL,
 UNIQUE(project_id,collector_id,instance_id,nonce)
 )`,
		`CREATE TABLE IF NOT EXISTS monitor_sources (
            id TEXT PRIMARY KEY,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            revision BIGINT NOT NULL, payload TEXT NOT NULL
        )`,
		`CREATE TABLE IF NOT EXISTS monitor_bindings (
            scenario_id TEXT PRIMARY KEY REFERENCES scenarios(id) ON DELETE CASCADE,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            revision BIGINT NOT NULL, payload TEXT NOT NULL
        )`,
		`CREATE TABLE IF NOT EXISTS run_monitor_sessions (
            test_id TEXT PRIMARY KEY REFERENCES tests(id) ON DELETE CASCADE,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            started_at DATETIME NOT NULL, stopped_at DATETIME, binding_revision BIGINT NOT NULL
        )`,
		// pack, has_provider_cursor and retired_continuations_pending are
		// derived from payload by runMonitorJobPayloadValues, which every
		// payload write uses (WP5.6).
		`CREATE TABLE IF NOT EXISTS run_monitor_jobs (
            id TEXT PRIMARY KEY,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
            collector_id TEXT NOT NULL, state TEXT NOT NULL, next_sequence BIGINT NOT NULL DEFAULT 0,
            expires_at DATETIME NOT NULL, payload TEXT NOT NULL,
            source_id TEXT,
            management_config_key TEXT,
            pack TEXT NOT NULL DEFAULT '',
            has_provider_cursor ` + dialect.booleanColumnDDL(true, false) + `,
            retired_continuations_pending ` + dialect.booleanColumnDDL(true, false) + `
        )`,
		`CREATE TABLE IF NOT EXISTS run_monitor_batches (
            job_id TEXT NOT NULL REFERENCES run_monitor_jobs(id) ON DELETE CASCADE,
            sequence BIGINT NOT NULL, digest TEXT NOT NULL, artifact_key TEXT NOT NULL,
            sample_count INTEGER NOT NULL, received_at DATETIME NOT NULL,
            evidence_version BIGINT,
            management_snapshot_count BIGINT,
            management_row_count BIGINT,
            collection_generation BIGINT,
            management_poll_id TEXT,
            PRIMARY KEY(job_id, sequence)
        )`,
		`CREATE TABLE IF NOT EXISTS baseline_comparison_snapshots (
            id TEXT PRIMARY KEY, project_id TEXT NOT NULL, test_id TEXT NOT NULL,
            payload TEXT NOT NULL, created_at DATETIME NOT NULL,
            FOREIGN KEY (test_id) REFERENCES tests(id) ON DELETE CASCADE,
            FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
        )`,
		`CREATE TABLE IF NOT EXISTS scenario_comparison_policies (
            scenario_id TEXT PRIMARY KEY, project_id TEXT NOT NULL,
            revision BIGINT NOT NULL, payload TEXT NOT NULL,
            FOREIGN KEY (scenario_id) REFERENCES scenarios(id) ON DELETE CASCADE,
            FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
        )`,
		`CREATE TABLE IF NOT EXISTS script_library_assignments (
            item_id TEXT PRIMARY KEY,
            application_id TEXT,
            revision BIGINT NOT NULL DEFAULT 0,
            FOREIGN KEY (item_id) REFERENCES scripts(id) ON DELETE CASCADE,
            FOREIGN KEY (application_id) REFERENCES applications(id)
        )`,
		`CREATE TABLE IF NOT EXISTS script_library_assignments_releases (
            item_id TEXT NOT NULL,
            release_id TEXT NOT NULL,
            PRIMARY KEY(item_id, release_id),
            FOREIGN KEY (item_id) REFERENCES script_library_assignments(item_id) ON DELETE CASCADE,
            FOREIGN KEY (release_id) REFERENCES releases(id)
        )`,
		`CREATE TABLE IF NOT EXISTS scenario_library_assignments (
            item_id TEXT PRIMARY KEY,
            application_id TEXT,
            revision BIGINT NOT NULL DEFAULT 0,
            FOREIGN KEY (item_id) REFERENCES scenarios(id) ON DELETE CASCADE,
            FOREIGN KEY (application_id) REFERENCES applications(id)
        )`,
		`CREATE TABLE IF NOT EXISTS scenario_library_assignments_releases (
            item_id TEXT NOT NULL,
            release_id TEXT NOT NULL,
            PRIMARY KEY(item_id, release_id),
            FOREIGN KEY (item_id) REFERENCES scenario_library_assignments(item_id) ON DELETE CASCADE,
            FOREIGN KEY (release_id) REFERENCES releases(id)
        )`,
		`CREATE TABLE IF NOT EXISTS pod_capacity_reservations (
			target TEXT NOT NULL,
			test_id TEXT NOT NULL,
			incarnation TEXT NOT NULL,
			generation BIGINT NOT NULL,
			state TEXT NOT NULL,
			reservation_json TEXT NOT NULL,
			updated_at DATETIME NOT NULL,
			PRIMARY KEY(target, test_id)
		)`,
		`CREATE TABLE IF NOT EXISTS domains (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS domain_feature_policies (
			domain_id TEXT PRIMARY KEY,
			disabled_feature_ids_json TEXT NOT NULL,
			revision TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(domain_id) REFERENCES domains(id)
		)`,
		`CREATE TABLE IF NOT EXISTS application_repositories (
			id TEXT PRIMARY KEY,
			domain_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(domain_id),
			FOREIGN KEY(domain_id) REFERENCES domains(id)
		)`,
		`CREATE TABLE IF NOT EXISTS repository_categories (
			id TEXT PRIMARY KEY,
			domain_id TEXT NOT NULL,
			repository_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT,
			sort_order INTEGER DEFAULT 0,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(domain_id) REFERENCES domains(id),
			FOREIGN KEY(repository_id) REFERENCES application_repositories(id)
		)`,
		`CREATE TABLE IF NOT EXISTS applications (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL CHECK (project_id <> '') REFERENCES projects(id),
			name TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS releases (
			id TEXT PRIMARY KEY,
			group_id TEXT,
			application_id TEXT NOT NULL,
			project_id TEXT NOT NULL CHECK (project_id <> '') REFERENCES projects(id),
			name TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			archived_at DATETIME,
			FOREIGN KEY(application_id) REFERENCES applications(id)
		)`,
		`CREATE TABLE IF NOT EXISTS release_sla_waivers (
			id TEXT PRIMARY KEY,
			release_id TEXT NOT NULL,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			scope TEXT NOT NULL,
			reason TEXT NOT NULL,
			approved_by TEXT,
			status TEXT NOT NULL,
			expires_at DATETIME,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(release_id) REFERENCES releases(id),
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS scenarios (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			content_revision TEXT,
			ref_key TEXT,
			materialization_key TEXT,
			name TEXT NOT NULL,
			workload_shape_id TEXT,
			duration TEXT NOT NULL,
			start_delay TEXT,
			scenario_mode TEXT,
 termination_mode TEXT NOT NULL DEFAULT 'duration',
			shakeout_enabled ` + dialect.booleanColumnDDL(false, false) + `,
			resource_baseline_enabled ` + dialect.booleanColumnDDL(false, false) + `,
			assignment_json TEXT,
			goal_config_json TEXT,
			runtime_settings_json TEXT,
			traffic_profile_json TEXT,
			joint_evidence_json TEXT,
			telemetry_acceptance_policy_id TEXT,
			telemetry_budget_policy_id TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS scenario_schedules (
			id TEXT PRIMARY KEY,
			scenario_id TEXT NOT NULL,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			revision INTEGER DEFAULT 1,
			name TEXT NOT NULL,
			cron_expr TEXT NOT NULL,
			timezone TEXT,
			release_id TEXT,
			timeslot_id TEXT,
			run_name_template TEXT,
			enabled ` + dialect.booleanColumnDDL(false, true) + `,
			approval_policy TEXT,
			missed_run_policy TEXT,
			conflict_summary TEXT,
			next_required_action TEXT,
			pending_approval_id TEXT,
			owner_subject TEXT,
			owner_display_name TEXT,
			governance_json TEXT,
			blackout_windows_json TEXT,
			maintenance_windows_json TEXT,
			availability_windows_json TEXT,
			analysis_policy_selections_json TEXT,
			last_run_test_id TEXT,
			last_run_at DATETIME,
			next_run_at DATETIME,
			disabled_from DATETIME,
			disabled_until DATETIME,
			last_error TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(scenario_id) REFERENCES scenarios(id),
			FOREIGN KEY(release_id) REFERENCES releases(id),
			FOREIGN KEY(last_run_test_id) REFERENCES tests(id),
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE,
			FOREIGN KEY(timeslot_id) REFERENCES capacity_reservations(id)
		)`,
		`CREATE TABLE IF NOT EXISTS scenario_schedule_occurrences (
			id TEXT PRIMARY KEY,
			schedule_id TEXT NOT NULL,
			scenario_id TEXT NOT NULL,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			schedule_revision INTEGER DEFAULT 1,
			revision INTEGER NOT NULL DEFAULT 1,
			transition_token TEXT,
			planned_at DATETIME NOT NULL,
			materialized_at DATETIME,
			status TEXT NOT NULL,
			reason_code TEXT,
			test_id TEXT,
			approval_id TEXT,
			conflict_summary TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(schedule_id, planned_at),
			FOREIGN KEY(schedule_id) REFERENCES scenario_schedules(id),
			FOREIGN KEY(test_id) REFERENCES tests(id),
			FOREIGN KEY(scenario_id) REFERENCES scenarios(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE,
			FOREIGN KEY(approval_id) REFERENCES scenario_schedule_approvals(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE IF NOT EXISTS scenario_schedule_approvals (
			id TEXT PRIMARY KEY,
			schedule_id TEXT NOT NULL,
			scenario_id TEXT NOT NULL,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			schedule_revision INTEGER DEFAULT 1,
			policy TEXT NOT NULL,
			status TEXT NOT NULL,
			requested_by TEXT,
			requested_at DATETIME NOT NULL,
			resolved_by TEXT,
			resolved_at DATETIME,
			decision_reason TEXT,
			required_role TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(schedule_id) REFERENCES scenario_schedules(id),
			FOREIGN KEY(scenario_id) REFERENCES scenarios(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS scheduler_leases (
			name TEXT PRIMARY KEY,
			owner_id TEXT NOT NULL,
			generation BIGINT NOT NULL DEFAULT 1 CHECK (generation > 0),
			acquired_at DATETIME NOT NULL,
			expires_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS scheduler_content_revision (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			revision BIGINT NOT NULL CHECK (revision > 0)
		)`,
		`CREATE TABLE IF NOT EXISTS start_admission_revision (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			revision BIGINT NOT NULL CHECK (revision > 0)
		)`,
		// Run change log (WP5.4, run_change_log.go). test_id has no foreign
		// key: a delete entry must outlive its run (owner-approved R7
		// exception, schemaLintApprovedNewTableExceptions).
		`CREATE TABLE IF NOT EXISTS run_change_revision (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			revision BIGINT NOT NULL CHECK (revision > 0),
			pruned_through BIGINT NOT NULL DEFAULT 0 CHECK (pruned_through >= 0)
		)`,
		`CREATE TABLE IF NOT EXISTS run_change_log (
			revision BIGINT NOT NULL,
			test_id TEXT NOT NULL,
			op TEXT NOT NULL CHECK (op IN ('upsert', 'delete')),
			changed_at DATETIME NOT NULL,
			PRIMARY KEY (revision, test_id)
		)`,
		`CREATE TABLE IF NOT EXISTS replay_session_leases (
			session_id TEXT PRIMARY KEY,
			owner_token TEXT NOT NULL,
			project_id TEXT NOT NULL,
			state TEXT NOT NULL CHECK (state IN ('active', 'retained')),
			generation BIGINT NOT NULL DEFAULT 1 CHECK (generation > 0),
			expires_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS replay_artifact_receipts (
            session_id TEXT PRIMARY KEY,
            project_id TEXT NOT NULL,
            generation TEXT NOT NULL UNIQUE,
            owner_token TEXT NOT NULL,
            state TEXT NOT NULL CHECK (state IN ('staging','ready','cleanup')),
            spec_json TEXT NOT NULL,
            reserved_bytes BIGINT NOT NULL CHECK (reserved_bytes > 0),
            writer_joined INTEGER NOT NULL CHECK (writer_joined IN (0,1)),
            expires_at DATETIME NOT NULL
        )`,
		`CREATE TABLE IF NOT EXISTS deployment_leases (
			name TEXT PRIMARY KEY,
			owner_id TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			acquired_at DATETIME NOT NULL,
			expires_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			context_json TEXT NOT NULL DEFAULT '{}'
		)`,
		`CREATE TABLE IF NOT EXISTS scenario_scripts (
			scenario_id TEXT NOT NULL,
			sort_order INTEGER NOT NULL,
			name TEXT,
			script_id TEXT NOT NULL,
			vusers INTEGER,
			ramp_up TEXT,
			ramp_down TEXT,
			start_offset TEXT,
			stages_json TEXT,
			iterations INTEGER,
			initialization TEXT,
			role TEXT,
			runtime_settings_json TEXT,
			assignment_json TEXT,
			transaction_response_time_sla_ms REAL,
			parameter_overrides_json TEXT,
			PRIMARY KEY (scenario_id, sort_order),
			FOREIGN KEY(scenario_id) REFERENCES scenarios(id),
			FOREIGN KEY(script_id) REFERENCES scripts(id)
		)`,
		`CREATE TABLE IF NOT EXISTS shared_data_pools (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT,
			schema_json TEXT,
			columns_json TEXT,
			project_id TEXT NOT NULL CHECK (project_id <> '') REFERENCES projects(id),
			rows_revision BIGINT NOT NULL DEFAULT 0,
			row_count BIGINT NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			archived_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS shared_data_pool_rows (
			id TEXT PRIMARY KEY,
			pool_id TEXT NOT NULL,
			data_json TEXT NOT NULL,
			status TEXT,
			version INTEGER DEFAULT 1,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(pool_id) REFERENCES shared_data_pools(id)
		)`,
		`CREATE TABLE IF NOT EXISTS scenario_data_pool_bindings (
			id TEXT PRIMARY KEY,
			scenario_id TEXT NOT NULL,
			pool_id TEXT,
			alias TEXT NOT NULL,
			access_mode TEXT NOT NULL,
			selection_strategy TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			scope TEXT,
			project_table_id TEXT,
			live_options_json TEXT,
			UNIQUE(scenario_id, alias),
			FOREIGN KEY(scenario_id) REFERENCES scenarios(id),
			FOREIGN KEY(pool_id) REFERENCES shared_data_pools(id),
			FOREIGN KEY(project_table_id) REFERENCES project_live_tables(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS projects (
			id TEXT PRIMARY KEY,
			domain_id TEXT REFERENCES domains(id),
			category_id TEXT REFERENCES repository_categories(id),
			name TEXT NOT NULL,
			settings_json TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS project_secrets (
			project_id TEXT NOT NULL REFERENCES projects(id),
			secret_name TEXT NOT NULL,
			provider TEXT NOT NULL,
			ciphertext TEXT NOT NULL,
			wrapped_key_json TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			created_by TEXT,
			bound_values_json TEXT,
			PRIMARY KEY(project_id, secret_name)
		)`,
		`CREATE TABLE IF NOT EXISTS project_secret_provider_metadata (
			project_id TEXT NOT NULL REFERENCES projects(id),
			secret_name TEXT NOT NULL,
			provider TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			created_by TEXT,
			bound_values_json TEXT,
			PRIMARY KEY(project_id, secret_name)
		)`,
		`CREATE TABLE IF NOT EXISTS application_secrets (
			application_id TEXT NOT NULL REFERENCES applications(id),
			secret_name TEXT NOT NULL,
			provider TEXT NOT NULL,
			ciphertext TEXT NOT NULL,
			wrapped_key_json TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			created_by TEXT,
			bound_values_json TEXT,
			PRIMARY KEY(application_id, secret_name)
		)`,
		`CREATE TABLE IF NOT EXISTS application_secret_provider_metadata (
			application_id TEXT NOT NULL REFERENCES applications(id),
			secret_name TEXT NOT NULL,
			provider TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			created_by TEXT,
			bound_values_json TEXT,
			PRIMARY KEY(application_id, secret_name)
		)`,
		`CREATE TABLE IF NOT EXISTS protected_source_secret_sessions (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			actor_subject TEXT NOT NULL,
			capacity_slot INTEGER NOT NULL UNIQUE CHECK(capacity_slot >= 0 AND capacity_slot < 128),
			ciphertext TEXT NOT NULL,
			wrapped_key_json TEXT NOT NULL,
			expires_at DATETIME NOT NULL,
			created_at DATETIME NOT NULL,
			claim_token TEXT,
			claim_expires_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS runtime_secret_provisioning_attempts (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			resource_type TEXT NOT NULL DEFAULT 'test',
			test_id TEXT NOT NULL UNIQUE,
			materialization_key TEXT NOT NULL DEFAULT '',
			ref_key TEXT NOT NULL DEFAULT '',
			commit_fingerprint TEXT NOT NULL DEFAULT '',
			actor_subject TEXT NOT NULL UNIQUE,
			audit_actor_type TEXT NOT NULL DEFAULT 'system',
			audit_actor_subject TEXT NOT NULL DEFAULT 'controller:test-creation',
			audit_actor_display_name TEXT NOT NULL DEFAULT '',
			secret_names_json TEXT NOT NULL,
			lease_expires_at DATETIME NOT NULL,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS folders (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			parent_id TEXT,
			name TEXT NOT NULL,
			category TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id),
			FOREIGN KEY(parent_id) REFERENCES folders(id)
		)`,
		// scripts.import_source is the lower-cased import source the metadata
		// names, derived by syncScriptDerivedRowsTx after every content write
		// (WP5.6).
		`CREATE TABLE IF NOT EXISTS scripts (
			id TEXT PRIMARY KEY,
			content_revision TEXT,
			ref_key TEXT,
			name TEXT,
			protocol TEXT,
			version TEXT,
			project_id TEXT NOT NULL CHECK (project_id <> '') REFERENCES projects(id),
			folder_id TEXT REFERENCES folders(id),
			generated_by TEXT,
			generated_from TEXT,
			metadata_json TEXT,
			goal_config_json TEXT,
			config TEXT,
			data_sources TEXT,
			parameters TEXT,
			init TEXT,
			actions TEXT,
			teardown TEXT,
			created_at DATETIME,
			updated_at DATETIME,
			import_source TEXT
		)`,
		// The data pools a script's datasets link, one row per linking
		// dataset in script order, derived by syncScriptDerivedRowsTx after
		// every scripts content write (WP5.6). The pool key has no delete
		// action: DeleteDataPool refuses a linked pool.
		`CREATE TABLE IF NOT EXISTS script_data_pool_links (
 script_id TEXT NOT NULL REFERENCES scripts(id) ON DELETE CASCADE,
 ordinal INTEGER NOT NULL,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 pool_id TEXT NOT NULL REFERENCES shared_data_pools(id),
 alias TEXT NOT NULL,
 PRIMARY KEY(script_id, ordinal))`,
		`CREATE TABLE IF NOT EXISTS bruno_source_artifacts (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			artifact_kind TEXT NOT NULL,
			backend_key TEXT NOT NULL,
			sha256 TEXT NOT NULL,
			size_bytes INTEGER NOT NULL,
			manifest_sha256 TEXT,
			source_format TEXT,
			encryption_json TEXT NOT NULL,
			lifecycle_state TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			UNIQUE(project_id, artifact_kind, sha256)
		)`,
		`CREATE TABLE IF NOT EXISTS bruno_source_revisions (
			id TEXT PRIMARY KEY,
			script_id TEXT NOT NULL REFERENCES scripts(id),
			project_id TEXT NOT NULL REFERENCES projects(id),
			parent_revision_id TEXT REFERENCES bruno_source_revisions(id),
			active_flag INTEGER NOT NULL DEFAULT 0,
			raw_artifact_id TEXT NOT NULL REFERENCES bruno_source_artifacts(id),
			sanitized_artifact_id TEXT NOT NULL REFERENCES bruno_source_artifacts(id),
			-- Whether sanitized_artifact_id points at a genuinely sanitized
			-- document. Formats that retain source raw-only satisfy the NOT NULL
			-- constraint by pointing both columns at the raw artifact, so this
			-- flag -- not the column being populated -- is what authorizes serving
			-- the editor-visible sanitized download. Defaults to 0 so a row
			-- written by code that does not know about this column cannot
			-- accidentally publish raw source to a wider audience.
			sanitized_available INTEGER NOT NULL DEFAULT 0,
			source_format TEXT NOT NULL,
			compatibility_version TEXT NOT NULL,
			identity_map_json TEXT NOT NULL,
			import_options_json TEXT NOT NULL,
			dependency_snapshot_ref TEXT,
			security_profile_json TEXT NOT NULL,
			change_summary_json TEXT NOT NULL,
			secret_bindings_json TEXT NOT NULL,
			canonical_script_json TEXT NOT NULL,
			created_by TEXT,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS bruno_native_import_batches (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			source_profile TEXT NOT NULL DEFAULT 'bruno_native',
			receipt_version INTEGER NOT NULL DEFAULT 1,
			idempotency_key TEXT NOT NULL,
			request_digest_profile TEXT NOT NULL DEFAULT 'bruno-native-commit-v1',
			request_sha256 TEXT NOT NULL,
			raw_artifact_id TEXT NOT NULL REFERENCES bruno_source_artifacts(id),
			sanitized_artifact_id TEXT NOT NULL REFERENCES bruno_source_artifacts(id),
			candidate_ids_json TEXT NOT NULL,
			script_ids_json TEXT NOT NULL,
			scripts_json TEXT NOT NULL DEFAULT '[]',
			created_by TEXT,
			created_at DATETIME NOT NULL,
			-- Deliberately omits source_profile. It reads like a bug waiting for a
			-- second profile to register -- two formats picking the same key would
			-- collide instead of coexisting -- but the collision is unreachable:
			-- every caller sets idempotency_key to a protected import session id,
			-- which is a UUID, so no two profiles can choose the same string.
			-- Adding source_profile here would mean a full table rebuild in SQLite
			-- (a UNIQUE table constraint cannot be altered) on the table that holds
			-- commit receipts, which is the guard against a retry creating
			-- duplicate scripts. Verified 2026-07-27: real risk, no real benefit.
			-- Revisit only if some profile starts deriving keys from client input.
			UNIQUE(project_id, idempotency_key)
		)`,
		`CREATE TABLE IF NOT EXISTS direct_import_receipts (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			source_profile TEXT NOT NULL,
			operation_key_hash TEXT NOT NULL,
			request_sha256 TEXT NOT NULL,
			state TEXT NOT NULL CHECK(state IN ('pending', 'complete')),
			owner_token TEXT NOT NULL DEFAULT '',
			lease_expires_at DATETIME,
			script_ids_json TEXT NOT NULL DEFAULT '[]',
			scenario_id TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(project_id, source_profile, operation_key_hash)
		)`,
		`CREATE TABLE IF NOT EXISTS tests (
			id TEXT PRIMARY KEY,
			ref_key TEXT,
			name TEXT,
			status TEXT,
			application_id TEXT REFERENCES applications(id),
			release_id TEXT REFERENCES releases(id),
			scenario_id TEXT REFERENCES scenarios(id),
			project_id TEXT NOT NULL CHECK (project_id <> '') REFERENCES projects(id),
			folder_id TEXT REFERENCES folders(id),
			scenario_mode TEXT,
 termination_mode TEXT NOT NULL DEFAULT 'duration',
			shakeout_enabled ` + dialect.booleanColumnDDL(false, false) + `,
			resource_baseline_enabled ` + dialect.booleanColumnDDL(false, false) + `,
			start_delay TEXT,
			assignment_json TEXT,
			total_vusers INTEGER,
			duration_ns INTEGER,
			start_time DATETIME,
			scheduled_start_at DATETIME,
			started_at DATETIME,
			pending_since DATETIME,
			paused_at DATETIME,
			cumulative_pause_ns INTEGER NOT NULL DEFAULT 0,
			capacity_window_start_at DATETIME,
			capacity_window_end_at DATETIME,
			baseline_pinned ` + dialect.booleanColumnDDL(false, false) + `,
			baseline_pinned_at DATETIME,
			end_time DATETIME,
			error TEXT,
			created_by_subject TEXT,
			created_by_display_name TEXT,
			started_by_subject TEXT,
			started_by_display_name TEXT,
			stopped_by_subject TEXT,
			stopped_by_display_name TEXT,
			groups_json TEXT,
			data_pools_json TEXT,
			goal_config_json TEXT,
			traffic_profile_json TEXT,
			elk_capture_json TEXT,
			dynatrace_capture_json TEXT,
			monitor_bindings_json TEXT,
			trace_context_json TEXT,
			joint_evidence_json TEXT,
			analysis_policy_selections_json TEXT,
			telemetry_acceptance_policy_id TEXT,
			telemetry_budget_policy_id TEXT,
			scenario_auto_assigned INTEGER NOT NULL DEFAULT 0,
			start_authorization_json TEXT,
			execution_plan_approval_json TEXT,
			execution_plan_json TEXT,
			initial_provenance_json TEXT,
			timeslot_id TEXT,
			telemetry_checkpoint_json TEXT,
			telemetry_checkpoint_revision BIGINT NOT NULL DEFAULT 0,
			continuity_checkpoint_json TEXT,
			execution_generation BIGINT NOT NULL DEFAULT 0,
			runtime_settings_json TEXT,
			materialization_key TEXT,
			terminal_summary_json TEXT,
			interval_rows_pruned_at DATETIME,
			FOREIGN KEY(timeslot_id) REFERENCES capacity_reservations(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE IF NOT EXISTS test_history (
			test_id TEXT,
			timestamp DATETIME,
			metrics_json TEXT,
			FOREIGN KEY(test_id) REFERENCES tests(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS test_notes (
			id TEXT PRIMARY KEY,
			test_id TEXT NOT NULL,
			body TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			created_by TEXT,
			updated_by TEXT,
			FOREIGN KEY(test_id) REFERENCES tests(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS test_telemetry_policy_segments (
			test_id TEXT NOT NULL,
			sequence INTEGER NOT NULL,
			effective_at DATETIME NOT NULL,
			receipt_json TEXT NOT NULL,
			source TEXT NOT NULL,
			policy_id TEXT,
			request_id TEXT NOT NULL,
			requested_by_subject TEXT,
			requested_by_display_name TEXT,
			created_at DATETIME NOT NULL,
			PRIMARY KEY (test_id, sequence),
			UNIQUE (test_id, request_id),
			FOREIGN KEY(test_id) REFERENCES tests(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS test_interval_summaries (
			test_id TEXT,
			schema_version TEXT,
			timestamp DATETIME,
			active_vusers INTEGER,
			tps REAL,
			avg_response_ms REAL,
			error_pct REAL,
			total_transactions INTEGER,
			total_errors INTEGER,
			p50_ms REAL,
			p90_ms REAL,
			p95_ms REAL,
			p99_ms REAL,
			native_evidence_json TEXT,
			llm_json TEXT,
			java_http_json TEXT,
			messaging_json TEXT,
			messaging_progress_json TEXT,
			transactions_json TEXT,
			by_region_json TEXT,
			browser_json TEXT,
			browser_by_device_json TEXT,
			latency_json TEXT,
			network_phases_json TEXT,
			dropped_results_available BOOLEAN,
			dropped_results INTEGER,
			websocket_clients INTEGER,
			websocket_dropped_messages INTEGER,
			websocket_dropped_events INTEGER,
			generator_published_at DATETIME,
			controller_received_at DATETIME,
			collected_at DATETIME,
			published_at DATETIME,
			generator_processing_lag_ms REAL,
			transport_lag_ms REAL,
			controller_fanout_lag_ms REAL,
			sample_age_ms REAL,
			FOREIGN KEY(test_id) REFERENCES tests(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS confluence_connections (
			id TEXT PRIMARY KEY, project_id TEXT NOT NULL, name TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT FALSE, site_url TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL DEFAULT '', space_id TEXT NOT NULL DEFAULT '',
			parent_page_id TEXT NOT NULL DEFAULT '', token_secret_name TEXT NOT NULL DEFAULT '',
			auto_publish BOOLEAN NOT NULL DEFAULT FALSE,
			last_checked_at DATETIME, last_check_status TEXT NOT NULL DEFAULT '',
			last_check_message TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS confluence_publications (
			test_id TEXT NOT NULL, project_id TEXT NOT NULL, connection_id TEXT NOT NULL,
			page_id TEXT NOT NULL DEFAULT '', page_url TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL, error TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 0,
			automatic BOOLEAN NOT NULL DEFAULT FALSE,
			requested_by TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL, PRIMARY KEY(test_id, connection_id),
			FOREIGN KEY(test_id) REFERENCES tests(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS run_archives (
			test_id TEXT PRIMARY KEY,
			ref_key TEXT,
			schema_version TEXT,
			archive_backend TEXT,
			archive_path TEXT,
			manifest_path TEXT,
			manifest_sha256 TEXT,
			archive_uri TEXT,
			manifest_uri TEXT,
			transaction_count INTEGER,
			resource_sample_count INTEGER,
			interval_summary_count INTEGER,
			trend_point_json TEXT,
			created_at DATETIME,
			completed_at DATETIME,
			FOREIGN KEY(test_id) REFERENCES tests(id)
		)`,
		// Archive payloads live outside the relational store, so their deletion
		// cannot participate in the test/project transaction. Persist the complete
		// cleanup intent before removing run_archives/tests; a controller restart can
		// then retry physical cleanup without needing metadata that no longer exists.
		`CREATE TABLE IF NOT EXISTS archive_cleanup_jobs (
			test_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			archive_record_json TEXT NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			last_error TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		// Immutable object publications are replaced, never overwritten. Retain
		// every superseded pointer independently until physical deletion succeeds.
		`CREATE TABLE IF NOT EXISTS archive_version_cleanup_jobs (
			id TEXT PRIMARY KEY,
			test_id TEXT NOT NULL,
			project_id TEXT NOT NULL,
			archive_record_json TEXT NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			last_error TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS archive_finalization_jobs (
			test_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			archive_record_json TEXT NOT NULL,
			persist_artifacts INTEGER NOT NULL DEFAULT 1,
			generation INTEGER NOT NULL DEFAULT 1,
			intent_token TEXT NOT NULL DEFAULT '',
			refresh_token TEXT NOT NULL DEFAULT '',
			prepared_manifest_json TEXT NOT NULL DEFAULT '',
			attempts INTEGER NOT NULL DEFAULT 0,
			last_error TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(test_id) REFERENCES tests(id),
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS run_archive_collection_intents (
            test_id TEXT PRIMARY KEY,
            project_id TEXT NOT NULL,
            test_start_time DATETIME NOT NULL,
            intent_token TEXT NOT NULL,
            sources_json TEXT NOT NULL,
            cache_limit_bytes BIGINT NOT NULL DEFAULT 0,
            cached_sources_json TEXT NOT NULL DEFAULT '{}',
            attempts INTEGER NOT NULL DEFAULT 0,
            exhausted INTEGER NOT NULL DEFAULT 0,
            resolved INTEGER NOT NULL DEFAULT 0,
            created_at DATETIME NOT NULL,
            updated_at DATETIME NOT NULL,
            FOREIGN KEY(test_id) REFERENCES tests(id) ON DELETE CASCADE,
            FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
        )`,
		`CREATE TABLE IF NOT EXISTS run_archive_replica_holds (
            test_id TEXT PRIMARY KEY,
            project_id TEXT NOT NULL,
            test_start_time DATETIME NOT NULL,
            intent_token TEXT NOT NULL,
            fleet_id TEXT NOT NULL,
            namespace TEXT NOT NULL,
            workload_uid TEXT NOT NULL,
            replica_floor INTEGER NOT NULL,
            FOREIGN KEY(test_id) REFERENCES tests(id) ON DELETE CASCADE,
            FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
        )`,
		// A deleted test's ID keeps its project, so a later create cannot move the
		// ID to another project. No foreign keys: the record outlives the test and
		// its project.
		`CREATE TABLE IF NOT EXISTS deleted_test_identities (
			test_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			deleted_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS run_archive_failures (
			test_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			test_start_time DATETIME NOT NULL,
			test_end_time DATETIME NOT NULL,
			test_status TEXT NOT NULL,
			reason TEXT NOT NULL,
			recorded_at DATETIME NOT NULL,
			FOREIGN KEY(test_id) REFERENCES tests(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS archive_refresh_jobs (
			test_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			generation INTEGER NOT NULL DEFAULT 1,
			intent_token TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(test_id) REFERENCES tests(id),
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS app_settings (
			key TEXT PRIMARY KEY,
			value TEXT,
			updated_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS github_connections (
			user_id TEXT PRIMARY KEY,
			github_login TEXT,
			github_user_id TEXT,
			access_token_enc TEXT,
			refresh_token_enc TEXT,
			token_type TEXT,
			scopes TEXT,
			expires_at DATETIME,
			connected_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS github_connection_revocations (
			user_id TEXT PRIMARY KEY,
			revoked_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS github_script_links (
			script_id TEXT PRIMARY KEY,
			ref_key TEXT,
			owner TEXT,
			repo TEXT,
			branch TEXT,
			path TEXT,
			last_commit_sha TEXT,
			remote_blob_sha TEXT,
			remote_commit_sha TEXT,
			base_branch TEXT,
			base_blob_sha TEXT,
			base_missing ` + dialect.booleanColumnDDL(true, false) + `,
			content_hash TEXT,
			synced_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(script_id) REFERENCES scripts(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS github_script_sync_claims (
			script_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			claim_id TEXT NOT NULL,
			expires_at DATETIME NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(script_id) REFERENCES scripts(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS github_script_sync_targets (
			target_key TEXT PRIMARY KEY,
			owner_norm TEXT NOT NULL,
			repo_norm TEXT NOT NULL,
			branch TEXT NOT NULL,
			path TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(owner_norm, repo_norm, branch, path)
		)`,
		`CREATE TABLE IF NOT EXISTS github_script_sync_target_owners (
			target_key TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			script_id TEXT NOT NULL,
			owner_norm TEXT NOT NULL,
			repo_norm TEXT NOT NULL,
			branch TEXT NOT NULL,
			path TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(owner_norm, repo_norm, branch, path),
			FOREIGN KEY(target_key) REFERENCES github_script_sync_targets(target_key) ON DELETE CASCADE,
			FOREIGN KEY(script_id) REFERENCES scripts(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS github_script_sync_target_claims (
			target_key TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			script_id TEXT NOT NULL,
			claim_id TEXT NOT NULL,
			owner_norm TEXT NOT NULL,
			repo_norm TEXT NOT NULL,
			branch TEXT NOT NULL,
			path TEXT NOT NULL,
			expires_at DATETIME NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(owner_norm, repo_norm, branch, path),
			FOREIGN KEY(target_key) REFERENCES github_script_sync_targets(target_key) ON DELETE CASCADE,
			FOREIGN KEY(script_id) REFERENCES scripts(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS github_app_installations (
			installation_id INTEGER PRIMARY KEY,
			account_login TEXT,
			account_type TEXT,
			repository_selection TEXT,
			permissions_json TEXT,
			events_json TEXT,
			html_url TEXT,
			suspended_at DATETIME,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS github_sync_jobs (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			kind TEXT,
			status TEXT,
			owner TEXT,
			repo TEXT,
			branch TEXT,
			path TEXT,
			total INTEGER DEFAULT 0,
			processed INTEGER DEFAULT 0,
			created INTEGER DEFAULT 0,
			updated INTEGER DEFAULT 0,
			conflicts INTEGER DEFAULT 0,
			errors INTEGER DEFAULT 0,
			summary_json TEXT,
			started_by TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			completed_at DATETIME,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS github_webhook_deliveries (
			delivery_id TEXT PRIMARY KEY,
			event TEXT,
			action TEXT,
			owner TEXT,
			repo TEXT,
			ref TEXT,
			commit_sha TEXT,
			status TEXT,
			summary_json TEXT,
			received_at DATETIME NOT NULL,
			processed_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS github_check_links (
			id TEXT PRIMARY KEY,
			kind TEXT,
			test_id TEXT,
			script_id TEXT,
			owner TEXT,
			repo TEXT,
			commit_sha TEXT,
			check_run_id INTEGER,
			check_run_url TEXT,
			status TEXT,
			conclusion TEXT,
			pending_conclusion TEXT,
			published_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS github_check_intents (
			test_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			installation_id INTEGER NOT NULL,
			owner TEXT NOT NULL,
			repo TEXT NOT NULL,
			commit_sha TEXT NOT NULL,
			creation_claim TEXT,
			creation_claim_expires_at DATETIME,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id)
		)`,
		`CREATE TABLE IF NOT EXISTS powerbi_publishes (
			id TEXT PRIMARY KEY,
			test_id TEXT NOT NULL,
			project_id TEXT NOT NULL,
			workspace_id TEXT NOT NULL,
			dataset_id TEXT,
			dataset_name TEXT,
			schema_version INTEGER NOT NULL DEFAULT 1,
			status TEXT NOT NULL,
			run_rows_pushed INTEGER NOT NULL DEFAULT 0,
			transaction_rows_pushed INTEGER NOT NULL DEFAULT 0,
			transaction_rows_total INTEGER NOT NULL DEFAULT 0,
			error TEXT,
			requested_by TEXT,
			published_at DATETIME,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(test_id) REFERENCES tests(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS service_accounts (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT,
			owner_id TEXT,
			contact_email TEXT,
			key_hash TEXT NOT NULL UNIQUE,
			active ` + dialect.booleanColumnDDL(true, true) + `,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			last_used_at DATETIME,
			expires_at DATETIME,
			key_rotated_at DATETIME,
			rotation_interval_days INTEGER
		)`,
		// A service account's role grants, one row per role on one scope
		// (data-model remediation WP4.11). scope_type is global, project,
		// domain or application_repository; scope_id names the scope's row
		// ('' for global) and is polymorphic, so it has no foreign key:
		// project and domain deletion remove the rows by scope.
		`CREATE TABLE IF NOT EXISTS service_account_role_bindings (
 service_account_id TEXT NOT NULL REFERENCES service_accounts(id) ON DELETE CASCADE,
 scope_type TEXT NOT NULL,
 scope_id TEXT NOT NULL DEFAULT '',
 role TEXT NOT NULL,
 PRIMARY KEY(service_account_id, scope_type, scope_id, role))`,
		// A service account's API scopes in the order they were saved,
		// duplicates included (WP4.11).
		`CREATE TABLE IF NOT EXISTS service_account_scopes (
 service_account_id TEXT NOT NULL REFERENCES service_accounts(id) ON DELETE CASCADE,
 ordinal INTEGER NOT NULL,
 scope TEXT NOT NULL,
 PRIMARY KEY(service_account_id, ordinal))`,
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			subject TEXT NOT NULL UNIQUE,
			email TEXT,
			display_name TEXT,
			active ` + dialect.booleanColumnDDL(true, true) + `,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			last_seen_at DATETIME,
			disabled_at DATETIME,
			session_epoch INTEGER NOT NULL DEFAULT 0,
			identity_provider TEXT NOT NULL DEFAULT '',
			entra_cloud TEXT NOT NULL DEFAULT '',
			entra_tenant_id TEXT NOT NULL DEFAULT '',
			entra_object_id TEXT NOT NULL DEFAULT '',
			user_principal_name TEXT NOT NULL DEFAULT '',
			provisioned_by TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS user_role_bindings (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			scope_type TEXT NOT NULL,
			scope_id TEXT,
			role TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(user_id, scope_type, scope_id, role),
			FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS local_auth_credentials (
			username TEXT PRIMARY KEY,
			user_id TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS local_auth_sessions (
			token_hash TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			session_epoch INTEGER NOT NULL,
			created_at DATETIME NOT NULL,
			expires_at DATETIME NOT NULL,
			FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS local_auth_runtime (
			singleton_key TEXT PRIMARY KEY,
			generation TEXT NOT NULL,
			activated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS audit_events (
			id TEXT PRIMARY KEY,
			action TEXT NOT NULL,
			actor_type TEXT NOT NULL,
			actor_subject TEXT NOT NULL,
			actor_display_name TEXT,
			project_id TEXT,
			domain_id TEXT,
			resource_type TEXT,
			resource_id TEXT,
			status TEXT NOT NULL,
			details_json TEXT,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS usage_accounting_snapshots (
			id TEXT PRIMARY KEY,
			project_id TEXT CHECK (project_id <> ''),
			generated_at DATETIME NOT NULL,
			payload_json TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS external_result_imports (
			id TEXT PRIMARY KEY,
			provider TEXT NOT NULL,
			name TEXT NOT NULL,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			application_id TEXT REFERENCES applications(id),
			release_id TEXT,
			scenario_id TEXT,
			source TEXT,
			summary_json TEXT,
			raw_json TEXT,
			archive_record_json TEXT,
			created_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE,
			FOREIGN KEY(scenario_id) REFERENCES scenarios(id) ON DELETE SET NULL,
			FOREIGN KEY(release_id) REFERENCES releases(id)
		)`,
		`CREATE TABLE IF NOT EXISTS script_recordings (
			script_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			script_incarnation TEXT,
			schema_version TEXT,
			action_graph_digest TEXT,
			source TEXT,
			sensitivity TEXT,
			request_count INTEGER,
			observations_json TEXT,
			observations_projection_version INTEGER NOT NULL DEFAULT 0,
			observations_projected_at DATETIME,
			correlation_observations_json TEXT,
			correlation_status_version INTEGER NOT NULL DEFAULT 0,
			correlation_observation_count INTEGER NOT NULL DEFAULT 0,
			correlation_sidecar_version INTEGER NOT NULL DEFAULT 0,
			correlation_status_projected_at DATETIME,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(script_id) REFERENCES scripts(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS authoring_sessions (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			source TEXT NOT NULL,
			name TEXT NOT NULL,
			status TEXT NOT NULL,
			draft_json TEXT,
			review_state_json TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			last_accessed_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS capacity_reservations (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			scenario_id TEXT,
			start_at DATETIME NOT NULL,
			end_at DATETIME NOT NULL,
			timezone TEXT,
			requested_capacity_json TEXT,
			approval_state TEXT NOT NULL DEFAULT 'pending',
			approval_id TEXT,
			bound_test_id TEXT,
			bound_test_status TEXT,
			conflict_summary TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE,
			FOREIGN KEY(bound_test_id) REFERENCES tests(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE IF NOT EXISTS capacity_approval_locks (
			lock_key TEXT PRIMARY KEY,
			updated_at DATETIME NOT NULL
		)`,
		// cluster_connections registers the Kubernetes control planes a system
		// administrator has connected. Credentials are stored only as keywrap
		// envelopes (ciphertext + wrapped DEK), never in plaintext.
		//
		// tls_mode and aws_credential_mode are deliberately TEXT rather than
		// booleans ("use system roots", "use ambient credentials"): a TEXT
		// column passes through rewriteSQL untouched and needs none of the
		// three coordinated Postgres boolean entries, and neither
		// use_system_roots nor aws_ambient would match looksBooleanColumn, so
		// they would silently escape the Postgres boolean rewrite guard test.
		`CREATE TABLE IF NOT EXISTS cluster_connections (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT,
			kind TEXT NOT NULL DEFAULT 'generic',
			api_server_url TEXT,
			namespace TEXT NOT NULL,
			generator_selector TEXT,
			generator_statefulset TEXT,
			generator_container TEXT,
			ca_certificate_pem TEXT,
			tls_mode TEXT NOT NULL DEFAULT 'custom_ca',
			auth_mode TEXT NOT NULL DEFAULT 'in_cluster',
			azure_tenant_id TEXT,
			azure_client_id TEXT,
			azure_scope TEXT,
			azure_authority TEXT,
			client_secret_ciphertext TEXT,
			client_secret_wrapped_key TEXT,
			client_secret_env_var TEXT,
			static_token_ciphertext TEXT,
			static_token_wrapped_key TEXT,
			aws_region TEXT,
			aws_cluster_name TEXT,
			aws_credential_mode TEXT,
			aws_access_key_id TEXT,
			aws_role_arn TEXT,
			aws_sts_endpoint TEXT,
			aws_secret_key_ciphertext TEXT,
			aws_secret_key_wrapped_key TEXT,
			aws_external_id_ciphertext TEXT,
			aws_external_id_wrapped_key TEXT,
			status TEXT NOT NULL DEFAULT 'active',
			last_checked_at DATETIME,
			last_check_status TEXT,
			last_check_message TEXT,
			labels_json TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		// Cloud connections hold reusable provider control-plane identity while
		// execution targets below name concrete placements. Keeping these rows
		// separate prevents one credential envelope being copied for every warm
		// app, burst job, ECS service, or task definition.
		`CREATE TABLE IF NOT EXISTS cloud_connections (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT,
			provider TEXT NOT NULL,
			auth_mode TEXT NOT NULL,
			azure_cloud TEXT,
			azure_tenant_id TEXT,
			azure_subscription_id TEXT,
			azure_resource_group TEXT,
			azure_client_id TEXT,
			aws_partition TEXT,
			aws_account_id TEXT,
			aws_region TEXT,
			aws_access_key_id TEXT,
			aws_role_arn TEXT,
			client_secret_ciphertext TEXT,
			client_secret_wrapped_key TEXT,
			aws_secret_key_ciphertext TEXT,
			aws_secret_key_wrapped_key TEXT,
			aws_external_id_ciphertext TEXT,
			aws_external_id_wrapped_key TEXT,
			credential_env_var TEXT,
			status TEXT NOT NULL DEFAULT 'active',
			last_checked_at DATETIME,
			last_check_status TEXT,
			last_check_message TEXT,
			labels_json TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS execution_targets (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT,
			kind TEXT NOT NULL,
			cloud_connection_id TEXT REFERENCES cloud_connections(id),
			cluster_connection_id TEXT REFERENCES cluster_connections(id),
			region TEXT,
			connectivity_mode TEXT NOT NULL DEFAULT 'direct',
			standing_owner TEXT NOT NULL DEFAULT 'apex',
			burst_owner TEXT NOT NULL DEFAULT 'disabled',
			archive_mode TEXT NOT NULL DEFAULT 'controller_pull',
			reverse_token_hash TEXT NOT NULL DEFAULT '',
			reverse_token_expires_at TEXT,
			reverse_previous_token_hash TEXT NOT NULL DEFAULT '',
			reverse_previous_token_valid_until TEXT,
			spec_json TEXT NOT NULL DEFAULT '',
			runtime_profiles_json TEXT NOT NULL DEFAULT '[]',
			capabilities_json TEXT NOT NULL DEFAULT '{}',
			status TEXT NOT NULL DEFAULT 'active',
			last_checked_at DATETIME,
			last_check_status TEXT,
			last_check_message TEXT,
			labels_json TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS import_assets (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			import_id TEXT NOT NULL,
			object_key TEXT NOT NULL,
			sha256 TEXT NOT NULL,
			size_bytes INTEGER NOT NULL,
			content_type TEXT,
			state TEXT NOT NULL,
			last_error TEXT,
			revision INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		// domain_deployment_targets is the superuser's per-domain deployment
		// constraint: which cloud a domain's fleet pools may scale into, and
		// the cluster connection new pools inherit.
		//
		// The ABSENCE of a row means "unconstrained". No row is ever seeded, so
		// every existing domain keeps exactly the behavior it has today — that
		// is the entire backward-compatibility story for this feature.
		//
		// provider is TEXT for the same reason tls_mode is: it passes through
		// rewriteSQL untouched and needs none of the coordinated Postgres
		// boolean entries.
		//
		// default_cluster_id is NULLable rather than '' NOT NULL because SQLite
		// runs with _pragma=foreign_keys(ON): an empty string satisfies no
		// reference, but NULL does.
		`CREATE TABLE IF NOT EXISTS domain_deployment_targets (
			domain_id TEXT PRIMARY KEY,
			provider TEXT NOT NULL,
			default_cluster_id TEXT REFERENCES cluster_connections(id),
			default_execution_target_id TEXT REFERENCES execution_targets(id),
			updated_by_subject TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(domain_id) REFERENCES domains(id)
		)`,
		`CREATE TABLE IF NOT EXISTS domain_execution_target_allowlist (
			domain_id TEXT NOT NULL REFERENCES domains(id),
			execution_target_id TEXT NOT NULL REFERENCES execution_targets(id),
			PRIMARY KEY(domain_id, execution_target_id)
		)`,
		`CREATE TABLE IF NOT EXISTS fleet_pools (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT,
			cloud_provider TEXT NOT NULL,
			region TEXT,
			min_size INTEGER DEFAULT 0,
			max_size INTEGER DEFAULT 0,
			desired_size INTEGER DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'active',
			tags_json TEXT,
			cluster_id TEXT NOT NULL DEFAULT '',
			execution_target_id TEXT NOT NULL DEFAULT '',
			allocation_json TEXT NOT NULL DEFAULT '',
			domain_id TEXT NOT NULL DEFAULT '',
			lifecycle_mode TEXT NOT NULL DEFAULT 'standing',
			warm_floor INTEGER NOT NULL DEFAULT 0,
			readiness_timeout_seconds INTEGER NOT NULL DEFAULT 300,
			idle_grace_seconds INTEGER NOT NULL DEFAULT 300,
			runtime_profile_id TEXT NOT NULL DEFAULT '',
			capacity_admission TEXT NOT NULL DEFAULT 'strict',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS fleet_pool_members (
			id TEXT PRIMARY KEY,
			pool_id TEXT NOT NULL,
			generator_id TEXT NOT NULL,
			target TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'provisioned',
			joined_at DATETIME NOT NULL,
			UNIQUE(pool_id, generator_id),
			FOREIGN KEY(pool_id) REFERENCES fleet_pools(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS generator_metadata (
			generator_id TEXT PRIMARY KEY,
			target TEXT,
			fleet_pool_id TEXT,
			region TEXT,
			provider_id TEXT,
			provider_status TEXT,
			cordoned INTEGER DEFAULT 0,
			tags_json TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(fleet_pool_id) REFERENCES fleet_pools(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE IF NOT EXISTS provisioning_requests (
			id TEXT PRIMARY KEY,
			revision INTEGER NOT NULL DEFAULT 1,
			attempt_token TEXT,
			fleet_pool_id TEXT NOT NULL,
			project_id TEXT CHECK (project_id <> ''),
			status TEXT NOT NULL DEFAULT 'pending',
			desired_count INTEGER NOT NULL DEFAULT 0,
			execution_target_id TEXT,
			provider_operation_id TEXT,
			idempotency_key TEXT,
			observed_count INTEGER NOT NULL DEFAULT 0,
			ready_count INTEGER NOT NULL DEFAULT 0,
			pending_count INTEGER NOT NULL DEFAULT 0,
			draining_count INTEGER NOT NULL DEFAULT 0,
			failed_count INTEGER NOT NULL DEFAULT 0,
			deadline_at DATETIME,
			last_error TEXT,
			reason TEXT,
			requested_by_subject TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			completed_at DATETIME,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS provisioning_events (
			id TEXT PRIMARY KEY,
			request_id TEXT NOT NULL,
			event_type TEXT NOT NULL,
			message TEXT,
			timestamp DATETIME NOT NULL,
			FOREIGN KEY(request_id) REFERENCES provisioning_requests(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS capacity_instance_intents (
			id TEXT PRIMARY KEY,
			execution_target_id TEXT NOT NULL,
			fleet_pool_id TEXT NOT NULL,
			test_id TEXT,
			provisioning_request_id TEXT,
			client_token TEXT NOT NULL,
			launch_nonce TEXT NOT NULL,
			generator_id TEXT NOT NULL,
			provider_id TEXT,
			state TEXT NOT NULL DEFAULT 'planned',
			archive_state TEXT NOT NULL DEFAULT 'pending',
			cleanup_deadline DATETIME,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(execution_target_id, client_token)
		)`,
		`CREATE TABLE IF NOT EXISTS reverse_generator_owners (
			generator_id TEXT PRIMARY KEY,
			execution_target_id TEXT NOT NULL,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS fleet_alert_acks (
			id TEXT PRIMARY KEY,
			alert_type TEXT NOT NULL,
			target TEXT NOT NULL,
			region TEXT,
			severity TEXT,
			summary TEXT,
			note TEXT,
			acknowledged_by_subject TEXT,
			acknowledged_by_display_name TEXT,
			acknowledged_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS execution_plans (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			revision INTEGER NOT NULL DEFAULT 1,
			name TEXT NOT NULL,
			description TEXT,
			entries_json TEXT,
			run_mode TEXT NOT NULL DEFAULT 'parallel',
			timeslot_id TEXT,
			application_id TEXT,
			release_id TEXT,
			overlap_policy TEXT,
			status TEXT DEFAULT 'draft',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE,
			FOREIGN KEY(application_id) REFERENCES applications(id),
			FOREIGN KEY(release_id) REFERENCES releases(id),
			FOREIGN KEY(timeslot_id) REFERENCES capacity_reservations(id)
		)`,
		`CREATE TABLE IF NOT EXISTS execution_plan_runs (
			id TEXT PRIMARY KEY,
			plan_id TEXT NOT NULL,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			run_mode TEXT NOT NULL DEFAULT 'sequential',
			status TEXT NOT NULL DEFAULT 'running',
			entries_json TEXT,
			transition_token TEXT NOT NULL DEFAULT '',
			revision INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			completed_at DATETIME,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS execution_plan_schedules (
			id TEXT PRIMARY KEY,
			plan_id TEXT NOT NULL,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			revision INTEGER DEFAULT 1,
			name TEXT NOT NULL,
			cron_expr TEXT NOT NULL,
			timezone TEXT,
			release_id TEXT,
			run_name_template TEXT,
			enabled ` + dialect.booleanColumnDDL(false, true) + `,
			missed_run_policy TEXT,
			conflict_summary TEXT,
			next_required_action TEXT,
			last_run_run_id TEXT,
			last_run_at DATETIME,
			next_run_at DATETIME,
			disabled_from DATETIME,
			disabled_until DATETIME,
			last_error TEXT,
			actor_type TEXT NOT NULL DEFAULT 'system',
			actor_subject TEXT NOT NULL DEFAULT 'controller:execution-plan-schedule',
			actor_display_name TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(plan_id) REFERENCES execution_plans(id),
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE,
			FOREIGN KEY(release_id) REFERENCES releases(id)
		)`,
		`CREATE TABLE IF NOT EXISTS execution_plan_approvals (
			id TEXT PRIMARY KEY,
			plan_id TEXT NOT NULL,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			policy TEXT NOT NULL,
			status TEXT NOT NULL,
			requested_by TEXT,
			requested_at DATETIME NOT NULL,
			resolved_by TEXT,
			resolved_at DATETIME,
			decision_reason TEXT,
			required_role TEXT,
			plan_content_hash TEXT,
			run_id TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(plan_id) REFERENCES execution_plans(id),
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS execution_plan_schedule_occurrences (
			id TEXT PRIMARY KEY,
			schedule_id TEXT NOT NULL,
			plan_id TEXT NOT NULL,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			schedule_revision INTEGER DEFAULT 1,
			revision INTEGER NOT NULL DEFAULT 1,
			transition_token TEXT NOT NULL DEFAULT '',
			planned_at DATETIME NOT NULL,
			materialized_at DATETIME,
			status TEXT NOT NULL,
			reason_code TEXT,
			run_id TEXT,
			approval_id TEXT,
			conflict_summary TEXT,
			actor_type TEXT NOT NULL DEFAULT 'system',
			actor_subject TEXT NOT NULL DEFAULT 'controller:execution-plan-schedule-occurrence',
			actor_display_name TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(schedule_id, planned_at),
			FOREIGN KEY(schedule_id) REFERENCES execution_plan_schedules(id),
			FOREIGN KEY(plan_id) REFERENCES execution_plans(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE,
			FOREIGN KEY(approval_id) REFERENCES execution_plan_approvals(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE IF NOT EXISTS object_repositories (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			name TEXT NOT NULL,
			description TEXT,
			source TEXT,
			objects_json TEXT,
			auto_promote_on_heal ` + dialect.booleanColumnDDL(false, false) + `,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS correlation_rulesets (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL CHECK (project_id <> ''),
			name TEXT NOT NULL,
			description TEXT,
			source TEXT,
			rules_json TEXT,
			rules_projection_version INTEGER NOT NULL DEFAULT 0,
			rules_projected_at DATETIME,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS threshold_evaluations (
            test_id TEXT PRIMARY KEY REFERENCES tests(id) ON DELETE CASCADE,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            evaluated_at DATETIME NOT NULL,
            covered INTEGER NOT NULL DEFAULT 0
        )`,
		`CREATE TABLE IF NOT EXISTS threshold_incidents (
            id TEXT PRIMARY KEY,
            project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
            test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
            test_name TEXT NOT NULL,
            incident_key TEXT NOT NULL,
            severity TEXT NOT NULL,
            payload_json TEXT NOT NULL,
            active ` + dialect.booleanColumnDDL(true, true) + `,
            first_seen_at DATETIME NOT NULL,
            last_seen_at DATETIME NOT NULL,
            resolved_at DATETIME,
            acknowledged_by TEXT NOT NULL DEFAULT '',
            acknowledged_at DATETIME
        )`,
		`CREATE TABLE IF NOT EXISTS monitoring_collectors (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT,
			token_hash TEXT NOT NULL,
			health TEXT NOT NULL DEFAULT 'unreachable',
			last_seen_at DATETIME,
			allowed_metric_packs_json TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS elk_connections (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT FALSE,
			endpoint TEXT NOT NULL DEFAULT '',
			index_pattern TEXT NOT NULL DEFAULT '',
			timestamp_field TEXT NOT NULL DEFAULT '@timestamp',
			level_field TEXT NOT NULL DEFAULT '',
			message_field TEXT NOT NULL DEFAULT '',
			test_id_field TEXT NOT NULL DEFAULT '',
			trace_id_field TEXT NOT NULL DEFAULT '',
			base_filter TEXT NOT NULL DEFAULT '',
			error_filter TEXT NOT NULL DEFAULT '',
			auth_type TEXT NOT NULL DEFAULT '',
			api_key_secret_name TEXT NOT NULL DEFAULT '',
			username_secret_name TEXT NOT NULL DEFAULT '',
			password_secret_name TEXT NOT NULL DEFAULT '',
			metric_aggregations_json TEXT NOT NULL DEFAULT '[]',
            elastic_profile_json TEXT NOT NULL DEFAULT '',
			last_checked_at DATETIME,
			last_check_status TEXT NOT NULL DEFAULT '',
			last_check_message TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(project_id, name)
		)`,
		`CREATE TABLE IF NOT EXISTS dynatrace_connections (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT FALSE,
			environment_url TEXT NOT NULL DEFAULT '',
			platform_url TEXT NOT NULL DEFAULT '',
			metrics_enabled BOOLEAN NOT NULL DEFAULT FALSE,
			problems_enabled BOOLEAN NOT NULL DEFAULT FALSE,
			logs_enabled BOOLEAN NOT NULL DEFAULT FALSE,
			environment_token_secret TEXT NOT NULL DEFAULT '',
			platform_auth_type TEXT NOT NULL DEFAULT '',
			platform_token_secret TEXT NOT NULL DEFAULT '',
			oauth_client_id_secret TEXT NOT NULL DEFAULT '',
			oauth_client_secret_secret TEXT NOT NULL DEFAULT '',
			oauth_resource TEXT NOT NULL DEFAULT '',
			oauth_scopes_json TEXT NOT NULL DEFAULT '[]',
			metric_queries_json TEXT NOT NULL DEFAULT '[]',
			problem_selector TEXT NOT NULL DEFAULT '',
			problem_entity_selector TEXT NOT NULL DEFAULT '',
			log_base_filter TEXT NOT NULL DEFAULT '',
			log_test_id_field TEXT NOT NULL DEFAULT '',
			log_timestamp_field TEXT NOT NULL DEFAULT 'timestamp',
			log_status_field TEXT NOT NULL DEFAULT 'status',
			log_message_field TEXT NOT NULL DEFAULT 'content',
			log_trace_id_field TEXT NOT NULL DEFAULT 'trace_id',
			poll_interval_seconds INTEGER NOT NULL DEFAULT 15,
			last_checked_at DATETIME,
			last_check_status TEXT NOT NULL DEFAULT '',
			last_check_message TEXT NOT NULL DEFAULT '',
			last_capability_health_json TEXT NOT NULL DEFAULT '{}',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			revision BIGINT NOT NULL DEFAULT 1,
			verified_revision BIGINT NOT NULL DEFAULT 0,
			native_config_json TEXT NOT NULL DEFAULT '{}',
			UNIQUE(project_id, name)
		)`,
		`CREATE TABLE IF NOT EXISTS reusable_blocks (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			name TEXT NOT NULL,
			kind TEXT,
			component_json TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		// Scenario-builder drafts saved to the project: not scenarios, so nothing
		// can launch one. scenario_id names the scenario an edit draft changes.
		`CREATE TABLE IF NOT EXISTS scenario_drafts (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			scenario_id TEXT,
			name TEXT NOT NULL,
			document_json TEXT NOT NULL,
			revision INTEGER NOT NULL DEFAULT 1,
			created_by TEXT,
			updated_by TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE,
			FOREIGN KEY(scenario_id) REFERENCES scenarios(id) ON DELETE CASCADE
		)`,
		// The dialect selects this boolean type and default explicitly; the
		// schema parity tests guard compatibility with existing databases.
		`CREATE TABLE IF NOT EXISTS grafana_dashboards (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT,
			source_title TEXT,
			source_uid TEXT,
			source_sha256 TEXT NOT NULL,
			schema_version INTEGER NOT NULL DEFAULT 0,
			enabled ` + dialect.booleanColumnDDL(false, true) + `,
			panels_json TEXT NOT NULL,
			bindings_json TEXT,
			diagnostics_json TEXT,
			created_by TEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS grafana_import_sessions (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			name TEXT,
			content TEXT NOT NULL,
			source_sha256 TEXT NOT NULL,
			expires_at DATETIME NOT NULL,
			claim_token TEXT,
			claimed_at DATETIME,
			created_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS dashboard_definitions (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT,
			owner TEXT,
			visibility TEXT NOT NULL DEFAULT 'project',
			revision BIGINT NOT NULL DEFAULT 1,
			definition_json TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS dashboard_definition_revisions (
			definition_id TEXT NOT NULL,
			project_id TEXT NOT NULL,
			revision BIGINT NOT NULL,
			name TEXT NOT NULL,
			description TEXT,
			owner TEXT,
			visibility TEXT NOT NULL,
			definition_json TEXT NOT NULL,
			saved_at DATETIME NOT NULL,
			PRIMARY KEY (definition_id, revision),
			FOREIGN KEY(definition_id) REFERENCES dashboard_definitions(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS grafana_dashboard_snapshots (
			test_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			payload_json TEXT NOT NULL,
			captured_at DATETIME NOT NULL,
			FOREIGN KEY(test_id) REFERENCES tests(id) ON DELETE CASCADE,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS rca_evidence_revisions (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
			revision BIGINT NOT NULL,
			created_at DATETIME NOT NULL,
			payload TEXT NOT NULL,
			UNIQUE(test_id, revision)
		)`,
		`CREATE TABLE IF NOT EXISTS rca_analyses (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
			revision BIGINT NOT NULL,
			state TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			completed_at DATETIME,
			input_digest TEXT NOT NULL,
			payload TEXT NOT NULL,
			owner TEXT NOT NULL DEFAULT '',
			lease_expires_at DATETIME,
			origin TEXT NOT NULL DEFAULT 'requested',
			UNIQUE(test_id, revision)
		)`,
		// Reviews of an analysis, kept apart from it.
		`CREATE TABLE IF NOT EXISTS rca_critiques (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
			analysis_id TEXT NOT NULL REFERENCES rca_analyses(id) ON DELETE CASCADE,
			created_at DATETIME NOT NULL,
			created_by TEXT NOT NULL DEFAULT '',
			payload TEXT NOT NULL
		)`,
		// Saved debug runs (single-user and multi-VUser evidence snapshots).
		`CREATE TABLE IF NOT EXISTS script_debug_runs (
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
		// One wrapped HMAC key per project, for business-key digests.
		`CREATE TABLE IF NOT EXISTS business_key_project_keys (
			project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
			wrapped_key TEXT NOT NULL,
			created_at DATETIME NOT NULL
		)`,
		// Retry fences for ordinary script/scenario creates. Keys and request
		// bodies are stored only as keyed digests.
		`CREATE TABLE IF NOT EXISTS authoring_mutation_receipts (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			actor TEXT NOT NULL,
			purpose TEXT NOT NULL,
			key_hash TEXT NOT NULL,
			request_digest TEXT NOT NULL,
			resource_type TEXT NOT NULL,
			resource_id TEXT NOT NULL,
			resource_revision TEXT NOT NULL DEFAULT '',
			outcome_version INTEGER NOT NULL DEFAULT 1,
			original_outcome TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL CHECK(state IN ('pending', 'complete')),
			owner_token TEXT NOT NULL DEFAULT '',
			lease_expires_at DATETIME,
			expires_at DATETIME NOT NULL,
			tombstoned_at DATETIME,
			tombstone_reason TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(project_id, actor, purpose, key_hash)
		)`,
		// Bounded analytical evaluations run by the shared leased-job runner.
		`CREATE TABLE IF NOT EXISTS feature_evaluation_jobs (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			actor TEXT NOT NULL,
			kind TEXT NOT NULL,
			idempotency_key_hash TEXT NOT NULL DEFAULT '',
			request TEXT NOT NULL,
			input_fingerprint TEXT NOT NULL,
			state TEXT NOT NULL CHECK(state IN ('queued', 'running', 'ready', 'failed', 'cancelled', 'expired')),
			revision BIGINT NOT NULL DEFAULT 1,
			owner TEXT NOT NULL DEFAULT '',
			lease_expires_at DATETIME,
			progress TEXT NOT NULL DEFAULT '',
			result TEXT NOT NULL DEFAULT '',
			result_sha256 TEXT NOT NULL DEFAULT '',
			failure TEXT NOT NULL DEFAULT '',
			hidden_at DATETIME,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			completed_at DATETIME,
			subject_id TEXT NOT NULL DEFAULT '',
			request_digest TEXT NOT NULL DEFAULT '',
			attempts INTEGER NOT NULL DEFAULT 0,
			failure_code TEXT NOT NULL DEFAULT '',
			result_bytes INTEGER NOT NULL DEFAULT 0
		)`,
		// Append-only qualification evidence behind support claims.
		`CREATE TABLE IF NOT EXISTS feature_acceptance_records (
			id TEXT PRIMARY KEY,
			requirement_id TEXT NOT NULL,
			feature TEXT NOT NULL,
			profile TEXT NOT NULL DEFAULT '',
			provider TEXT NOT NULL DEFAULT '',
			platform TEXT NOT NULL DEFAULT '',
			commit_sha TEXT NOT NULL,
			binary_sha256 TEXT NOT NULL DEFAULT '',
			suite TEXT NOT NULL,
			result TEXT NOT NULL CHECK(result IN ('passed', 'failed', 'pending', 'revoked')),
			artifacts TEXT NOT NULL DEFAULT '[]',
			notes TEXT NOT NULL DEFAULT '',
			recorded_at DATETIME NOT NULL,
			recorded_by TEXT NOT NULL,
			cohort_sha256 TEXT NOT NULL DEFAULT '',
			qualification TEXT NOT NULL DEFAULT 'null',
			seq BIGINT NOT NULL DEFAULT 0
		)`,
		// Durable receipts of optional evidence artifacts a generator produced
		// (native HARs): accepted once the controller durably holds one,
		// published with the run's archive, tombstoned when received after
		// publication or deletion. No foreign key: tombstones outlive the run.
		// The store validates kind, so a new evidence kind needs no DDL.
		`CREATE TABLE IF NOT EXISTS run_evidence_receipts (
			test_id TEXT NOT NULL,
			execution_generation BIGINT NOT NULL DEFAULT 0,
			source_identity TEXT NOT NULL,
			target TEXT NOT NULL DEFAULT '',
			source_generation TEXT NOT NULL,
			sequence BIGINT NOT NULL DEFAULT 0,
			kind TEXT NOT NULL,
			name TEXT NOT NULL,
			sha256 TEXT NOT NULL,
			bytes BIGINT NOT NULL,
			state TEXT NOT NULL CHECK(state IN ('accepted', 'published', 'tombstoned')),
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			PRIMARY KEY (test_id, source_identity, source_generation)
		)`,
		`CREATE TABLE IF NOT EXISTS admin_support_requests (
			id TEXT PRIMARY KEY,
			category TEXT NOT NULL CHECK(category IN ('assistance', 'bug')),
			severity TEXT NOT NULL CHECK(severity IN ('normal', 'high', 'blocking')),
			source TEXT NOT NULL CHECK(source IN ('operator_ui', 'ai_companion', 'agent_api', 'mcp')),
			status TEXT NOT NULL CHECK(status IN ('open', 'acknowledged', 'resolved')),
			status_updated_by TEXT NOT NULL DEFAULT '',
			status_updated_at DATETIME,
			delivery_status TEXT NOT NULL CHECK(delivery_status IN ('pending', 'accepted', 'failed')),
			delivery_attempts INTEGER NOT NULL DEFAULT 0,
			delivery_error TEXT NOT NULL DEFAULT '',
			reporter_type TEXT NOT NULL CHECK(reporter_type IN ('user', 'service_account', 'dev_mode')),
			reporter_id TEXT NOT NULL DEFAULT '',
			reporter_subject TEXT NOT NULL DEFAULT '',
			reporter_display_name TEXT NOT NULL DEFAULT '',
			reporter_email TEXT NOT NULL DEFAULT '',
			reporter_contact_note TEXT NOT NULL DEFAULT '',
			project_id TEXT REFERENCES projects(id) ON DELETE SET NULL,
			test_id TEXT REFERENCES tests(id) ON DELETE SET NULL,
			script_id TEXT REFERENCES scripts(id) ON DELETE SET NULL,
			page_route TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL,
			description TEXT NOT NULL,
			diagnostic_bundle_json TEXT NOT NULL DEFAULT '{}',
			idempotency_key_hash TEXT,
			idempotency_request_hash TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
	}, append(append(append(liveTableSchemaStatements(), projectLiveTableSchemaStatements()...), rendezvousSchemaStatements()...), entraSchemaStatements()...)...)
}

// schemaIndex is a CREATE INDEX statement plus the index name used in error
// reporting. online defers the build on PostgreSQL to the online builder when
// the table already exists (schema_online_indexes.go); SQLite ignores it.
type schemaIndex struct {
	query string
	// postgres, when set, is the statement PostgreSQL builds instead of
	// query: the index orders on insert_seq, a column only PostgreSQL has
	// (insertion_order.go). It is written as PostgreSQL runs it and passes
	// through rewriteSQL unchanged.
	postgres string
	name     string
	online   bool
}

// statement is the CREATE INDEX statement of index on dialect, before
// rewriteSQL.
func (index schemaIndex) statement(dialect storeDialect) string {
	if dialect == storeDialectPostgres && index.postgres != "" {
		return index.postgres
	}
	return index.query
}

var dataPoolRowsPageIndex = schemaIndex{
	query: `CREATE INDEX IF NOT EXISTS idx_shared_data_pool_rows_pool_created_id ON shared_data_pool_rows(pool_id, created_at, id)`,
	name:  "idx_shared_data_pool_rows_pool_created_id",
}

// schemaIndexes holds the indexes created after the base tables and
// migrations: the ones every release before the index wave declared, then the
// index wave (schema_index_wave.go). Unique indexes guard against duplicate
// reference keys; partial indexes skip NULL/empty values so legacy rows
// awaiting backfill do not collide. The order is part of the schema
// fingerprint.
var schemaIndexes = append(
	append(schemaIndexesBeforeIndexWave[:len(schemaIndexesBeforeIndexWave):len(schemaIndexesBeforeIndexWave)], schemaIndexWave...),
	schemaIndexesAfterIndexWave...,
)

var schemaIndexesAfterIndexWave = []schemaIndex{
	{name: "idx_admin_support_requests_project_id", query: `CREATE INDEX IF NOT EXISTS idx_admin_support_requests_project_id ON admin_support_requests(project_id)`},
	{name: "idx_admin_support_requests_test_id", query: `CREATE INDEX IF NOT EXISTS idx_admin_support_requests_test_id ON admin_support_requests(test_id)`},
	{name: "idx_admin_support_requests_script_id", query: `CREATE INDEX IF NOT EXISTS idx_admin_support_requests_script_id ON admin_support_requests(script_id)`},
	{name: "idx_admin_support_requests_status_created_at_id", query: `CREATE INDEX IF NOT EXISTS idx_admin_support_requests_status_created_at_id ON admin_support_requests(status, created_at DESC, id DESC)`},
	{name: "idx_admin_support_requests_created_at_id", query: `CREATE INDEX IF NOT EXISTS idx_admin_support_requests_created_at_id ON admin_support_requests(created_at DESC, id DESC)`},
	{name: "idx_admin_support_requests_idempotency_key_hash", query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_support_requests_idempotency_key_hash ON admin_support_requests(idempotency_key_hash)`},
	{name: "idx_rca_auto_admissions_project_id", query: `CREATE INDEX IF NOT EXISTS idx_rca_auto_admissions_project_id ON rca_auto_admissions(project_id)`},
	{name: "idx_service_account_role_bindings_scope_type_scope_id", query: `CREATE INDEX IF NOT EXISTS idx_service_account_role_bindings_scope_type_scope_id ON service_account_role_bindings(scope_type, scope_id)`},
	// WP4.5: an index leading on the child column of every reference it constrained (lint L1).
	{name: "idx_entra_graph_refreshes_user_id", query: `CREATE INDEX IF NOT EXISTS idx_entra_graph_refreshes_user_id ON entra_graph_refreshes(user_id)`},
	{name: "idx_execution_plan_schedule_occurrences_approval_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_schedule_occurrences_approval_id ON execution_plan_schedule_occurrences(approval_id)`},
	{name: "idx_execution_plan_schedule_occurrences_plan_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_schedule_occurrences_plan_id ON execution_plan_schedule_occurrences(plan_id)`},
	{name: "idx_execution_plan_schedules_release_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_schedules_release_id ON execution_plan_schedules(release_id)`},
	{name: "idx_execution_plans_application_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plans_application_id ON execution_plans(application_id)`},
	{name: "idx_execution_plans_release_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plans_release_id ON execution_plans(release_id)`},
	{name: "idx_execution_plans_timeslot_id", query: `CREATE INDEX IF NOT EXISTS idx_execution_plans_timeslot_id ON execution_plans(timeslot_id)`},
	{name: "idx_external_result_imports_release_id", query: `CREATE INDEX IF NOT EXISTS idx_external_result_imports_release_id ON external_result_imports(release_id)`},
	{name: "idx_external_result_imports_scenario_id", query: `CREATE INDEX IF NOT EXISTS idx_external_result_imports_scenario_id ON external_result_imports(scenario_id)`},
	{name: "idx_scenario_data_pool_bindings_project_table_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_data_pool_bindings_project_table_id ON scenario_data_pool_bindings(project_table_id)`},
	{name: "idx_scenario_drafts_scenario_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_drafts_scenario_id ON scenario_drafts(scenario_id)`},
	{name: "idx_scenario_schedule_approvals_scenario_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedule_approvals_scenario_id ON scenario_schedule_approvals(scenario_id)`},
	{name: "idx_scenario_schedule_occurrences_approval_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedule_occurrences_approval_id ON scenario_schedule_occurrences(approval_id)`},
	{name: "idx_scenario_schedule_occurrences_scenario_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedule_occurrences_scenario_id ON scenario_schedule_occurrences(scenario_id)`},
	{name: "idx_scenario_schedules_timeslot_id", query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedules_timeslot_id ON scenario_schedules(timeslot_id)`},
	{name: "idx_script_recordings_project_id", query: `CREATE INDEX IF NOT EXISTS idx_script_recordings_project_id ON script_recordings(project_id)`},
	// WP5.4: the leader's 24-hour prune of the run change log (PruneRunChangeLog).
	{name: "idx_run_change_log_changed_at", query: `CREATE INDEX IF NOT EXISTS idx_run_change_log_changed_at ON run_change_log(changed_at)`},
	// WP5.6 promoted fields. Script data pool links by project
	// (ListProjectDataPoolScriptLinks) and by pool (DeleteDataPool's link
	// check, and the pool foreign key).
	{name: "idx_script_data_pool_links_project_id", query: `CREATE INDEX IF NOT EXISTS idx_script_data_pool_links_project_id ON script_data_pool_links(project_id)`},
	{name: "idx_script_data_pool_links_pool_id", query: `CREATE INDEX IF NOT EXISTS idx_script_data_pool_links_pool_id ON script_data_pool_links(pool_id)`},
	// Re-import matching (ListImportedScriptIdentities).
	{name: "idx_scripts_project_id_import_source", online: true, query: `CREATE INDEX IF NOT EXISTS idx_scripts_project_id_import_source ON scripts(project_id, import_source)`},
	// Dynatrace cancellation cleanup (PollDynatraceCancellationJobs), in its
	// ORDER BY.
	{name: "idx_run_monitor_jobs_pack_has_provider_cursor_expires_at_id", online: true, query: `CREATE INDEX IF NOT EXISTS idx_run_monitor_jobs_pack_has_provider_cursor_expires_at_id ON run_monitor_jobs(pack, has_provider_cursor, expires_at, id)`},
}

var schemaIndexesBeforeIndexWave = []schemaIndex{
	{name: "idx_users_entra_identity", query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_users_entra_identity ON users(entra_tenant_id, entra_object_id) WHERE entra_object_id <> ''`},
	{name: "idx_entra_login_attempts_expiry", query: `CREATE INDEX IF NOT EXISTS idx_entra_login_attempts_expiry ON entra_login_attempts(expires_at)`},
	{name: "idx_entra_sessions_expiry", query: `CREATE INDEX IF NOT EXISTS idx_entra_sessions_expiry ON entra_sessions(expires_at)`},
	{name: "idx_entra_sessions_user", query: `CREATE INDEX IF NOT EXISTS idx_entra_sessions_user ON entra_sessions(user_id, expires_at)`},
	{name: "idx_directory_grants_scope", query: `CREATE INDEX IF NOT EXISTS idx_directory_grants_scope ON directory_role_mapping_grants(scope_type, scope_id)`},
	{name: "idx_directory_memberships_source", query: `CREATE INDEX IF NOT EXISTS idx_directory_memberships_source ON user_directory_memberships(kind, external_id)`},
	{query: `CREATE INDEX IF NOT EXISTS idx_telemetry_notification_run ON telemetry_notification_events(test_id,id)`, name: "idx_telemetry_notification_run"},
	{query: `CREATE INDEX IF NOT EXISTS idx_telemetry_notification_due ON telemetry_notification_deliveries(state,next_attempt,event_id,destination)`, name: "idx_telemetry_notification_due"},

	{query: `CREATE INDEX IF NOT EXISTS idx_prometheus_connections_project ON prometheus_connections(project_id,name,id)`, name: "idx_prometheus_connections_project"},
	{name: "idx_monitor_evidence_scope_time", query: `CREATE INDEX IF NOT EXISTS idx_monitor_evidence_scope_time ON run_monitor_observation_heads(job_id,diagnostic_kind,evidence_time,record_key) WHERE record_kind='diagnostic'`},
	{name: "idx_monitor_evidence_trace", query: `CREATE INDEX IF NOT EXISTS idx_monitor_evidence_trace ON run_monitor_observation_heads(job_id,evidence_trace_id,record_key) WHERE record_kind='diagnostic'`},
	{query: `CREATE INDEX IF NOT EXISTS idx_elastic_inspections_poll ON elastic_inspections(collector_id,state,expires_at)`, name: "idx_elastic_inspections_poll"},
	{query: `CREATE INDEX IF NOT EXISTS idx_dynatrace_operations_poll ON dynatrace_operations(collector_id,state,expires_at)`, name: "idx_dynatrace_operations_poll"},
	{query: `CREATE INDEX IF NOT EXISTS idx_appdynamics_inspections_poll ON appdynamics_inspections(collector_id,state,expires_at)`, name: "idx_appdynamics_inspections_poll"},
	{query: `CREATE INDEX IF NOT EXISTS idx_appdynamics_quota_expiry ON appdynamics_quota_leases(resource_key,expires_at)`, name: "idx_appdynamics_quota_expiry"},
	// On PostgreSQL the trailing insert_seq and id let a backward scan
	// deliver ListObjectActivity's newest-first order (newestFirst), so a
	// page, or a keyset page after a cursor, reads only the rows it returns.
	{query: `CREATE INDEX IF NOT EXISTS idx_object_activity_scope_time ON object_activity_events(project_id,created_at,id)`, name: "idx_object_activity_scope_time",
		postgres: `CREATE INDEX IF NOT EXISTS idx_object_activity_scope_time ON object_activity_events(project_id,created_at,insert_seq NULLS FIRST,id)`},
	{query: `CREATE INDEX IF NOT EXISTS idx_object_activity_resource_time ON object_activity_events(project_id,resource_type,resource_id,created_at)`, name: "idx_object_activity_resource_time"},
	{query: `CREATE INDEX IF NOT EXISTS idx_object_activity_summary ON object_activity_events(project_id,resource_type,resource_id,action,status,created_at)`, name: "idx_object_activity_summary"},
	{query: `CREATE INDEX IF NOT EXISTS idx_preparations_test ON preparations(test_id, expires_at)`, name: "idx_preparations_test"},
	{query: `CREATE INDEX IF NOT EXISTS idx_analysis_upload_cursor ON analysis_upload_writers(project_id,import_id,file_id,chunk_offset)`, name: "idx_analysis_upload_cursor"},
	{query: `CREATE INDEX IF NOT EXISTS idx_analysis_attempt_project_import ON analysis_attempt_journal(project_id,import_id)`, name: "idx_analysis_attempt_project_import"},
	{query: `CREATE INDEX IF NOT EXISTS idx_analysis_imports_project ON analysis_imports(project_id, state)`, name: "idx_analysis_imports_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_monitor_jobs_source ON run_monitor_jobs(project_id,source_id,state)`, name: "idx_monitor_jobs_source"},
	{query: `CREATE INDEX IF NOT EXISTS idx_monitor_jobs_management ON run_monitor_jobs(project_id,source_id,management_config_key,state,expires_at)`, name: "idx_monitor_jobs_management"},
	{query: `CREATE INDEX IF NOT EXISTS idx_monitor_polls_source ON monitor_management_polls(project_id,source_id,poll_sequence)`, name: "idx_monitor_polls_source"},
	{query: `CREATE INDEX IF NOT EXISTS idx_monitor_polls_retention ON monitor_management_polls(created_at,id,project_id) WHERE state IN ('accepted','abandoned')`, name: "idx_monitor_polls_retention"},
	{query: `CREATE INDEX IF NOT EXISTS idx_monitor_polls_configuration ON monitor_management_polls(project_id,source_id,collector_id,source_revision,scope_hash,identity_hash,poll_sequence)`, name: "idx_monitor_polls_configuration"},
	{query: `CREATE INDEX IF NOT EXISTS idx_monitor_batches_poll ON run_monitor_batches(management_poll_id)`, name: "idx_monitor_batches_poll"},
	{query: `CREATE INDEX IF NOT EXISTS idx_monitor_sources_project ON monitor_sources(project_id)`, name: "idx_monitor_sources_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_run_monitor_jobs_poll ON run_monitor_jobs(collector_id, state, expires_at)`, name: "idx_run_monitor_jobs_poll"},
	{query: `CREATE INDEX IF NOT EXISTS idx_run_monitor_jobs_test ON run_monitor_jobs(test_id)`, name: "idx_run_monitor_jobs_test"},
	{query: `CREATE INDEX IF NOT EXISTS idx_local_auth_sessions_user ON local_auth_sessions(user_id)`, name: "idx_local_auth_sessions_user"},
	{query: `CREATE INDEX IF NOT EXISTS idx_local_auth_sessions_expiry ON local_auth_sessions(expires_at)`, name: "idx_local_auth_sessions_expiry"},
	{query: `CREATE INDEX IF NOT EXISTS idx_import_assets_project ON import_assets(project_id)`, name: "idx_import_assets_project"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_releases_application_group ON releases(application_id, group_id) WHERE group_id IS NOT NULL AND group_id != ''`, name: "idx_releases_application_group"},
	{query: `CREATE INDEX IF NOT EXISTS idx_releases_project_group_updated ON releases(project_id, group_id, updated_at DESC, id)`, name: "idx_releases_project_group_updated"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_scripts_ref_key ON scripts(ref_key) WHERE ref_key IS NOT NULL AND ref_key != ''`, name: "idx_scripts_ref_key"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_scenarios_ref_key ON scenarios(ref_key) WHERE ref_key IS NOT NULL AND ref_key != ''`, name: "idx_scenarios_ref_key"},
	{query: `CREATE INDEX IF NOT EXISTS idx_scenarios_project_id_updated_at ON scenarios(project_id, updated_at DESC)`, name: "idx_scenarios_project_id_updated_at"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_tests_ref_key ON tests(ref_key) WHERE ref_key IS NOT NULL AND ref_key != ''`, name: "idx_tests_ref_key"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_run_archives_ref_key ON run_archives(ref_key) WHERE ref_key IS NOT NULL AND ref_key != ''`, name: "idx_run_archives_ref_key"},
	{query: `CREATE INDEX IF NOT EXISTS idx_archive_cleanup_jobs_updated ON archive_cleanup_jobs(updated_at)`, name: "idx_archive_cleanup_jobs_updated"},
	{query: `CREATE INDEX IF NOT EXISTS idx_archive_version_cleanup_jobs_updated ON archive_version_cleanup_jobs(updated_at)`, name: "idx_archive_version_cleanup_jobs_updated"},
	{query: `CREATE INDEX IF NOT EXISTS idx_archive_version_cleanup_jobs_test ON archive_version_cleanup_jobs(test_id)`, name: "idx_archive_version_cleanup_jobs_test"},
	{query: `CREATE INDEX IF NOT EXISTS idx_run_archive_collection_pending ON run_archive_collection_intents(resolved, exhausted, updated_at)`, name: "idx_run_archive_collection_pending"},
	{query: `CREATE INDEX IF NOT EXISTS idx_run_archive_replica_holds_scope ON run_archive_replica_holds(fleet_id, namespace, workload_uid)`, name: "idx_run_archive_replica_holds_scope"},
	{query: `CREATE INDEX IF NOT EXISTS idx_archive_finalization_jobs_updated ON archive_finalization_jobs(updated_at)`, name: "idx_archive_finalization_jobs_updated"},
	{query: `CREATE INDEX IF NOT EXISTS idx_archive_refresh_jobs_updated ON archive_refresh_jobs(updated_at)`, name: "idx_archive_refresh_jobs_updated"},
	{query: `CREATE INDEX IF NOT EXISTS idx_test_notes_test_id ON test_notes(test_id)`, name: "idx_test_notes_test_id"},
	{query: `CREATE INDEX IF NOT EXISTS idx_powerbi_publishes_test ON powerbi_publishes(test_id)`, name: "idx_powerbi_publishes_test"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_confluence_auto_project ON confluence_connections(project_id) WHERE auto_publish=TRUE`, name: "idx_confluence_auto_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_confluence_publications_pending ON confluence_publications(status,updated_at)`, name: "idx_confluence_publications_pending"},
	{query: `CREATE INDEX IF NOT EXISTS idx_powerbi_publishes_dataset ON powerbi_publishes(dataset_id)`, name: "idx_powerbi_publishes_dataset"},
	{query: `CREATE INDEX IF NOT EXISTS idx_test_history_test_time ON test_history(test_id, timestamp)`, name: "idx_test_history_test_time"},
	{query: `CREATE INDEX IF NOT EXISTS idx_test_interval_summaries_test_time ON test_interval_summaries(test_id, timestamp)`, name: "idx_test_interval_summaries_test_time"},
	{query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedule_occurrences_project_time ON scenario_schedule_occurrences(project_id, planned_at)`, name: "idx_scenario_schedule_occurrences_project_time"},
	{query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedule_occurrences_status ON scenario_schedule_occurrences(status)`, name: "idx_scenario_schedule_occurrences_status"},
	{query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedule_occurrences_test_id ON scenario_schedule_occurrences(test_id)`, name: "idx_scenario_schedule_occurrences_test_id"},
	{query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_schedule_occurrences_project_time ON execution_plan_schedule_occurrences(project_id, planned_at)`, name: "idx_execution_plan_schedule_occurrences_project_time"},
	{query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_schedule_occurrences_retention ON execution_plan_schedule_occurrences(planned_at, status)`, name: "idx_execution_plan_schedule_occurrences_retention"},
	{query: `CREATE INDEX IF NOT EXISTS idx_scenario_schedule_occurrences_retention ON scenario_schedule_occurrences(planned_at, status)`, name: "idx_scenario_schedule_occurrences_retention"},
	{query: `CREATE INDEX IF NOT EXISTS idx_replay_session_leases_state_expiry ON replay_session_leases(state, expires_at)`, name: "idx_replay_session_leases_state_expiry"},
	{query: `CREATE INDEX IF NOT EXISTS idx_replay_session_leases_project_state_expiry ON replay_session_leases(project_id, state, expires_at)`, name: "idx_replay_session_leases_project_state_expiry"},
	{query: `CREATE INDEX IF NOT EXISTS idx_replay_artifact_receipts_project ON replay_artifact_receipts(project_id)`, name: "idx_replay_artifact_receipts_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_replay_artifact_receipts_cleanup ON replay_artifact_receipts(writer_joined,expires_at,session_id)`, name: "idx_replay_artifact_receipts_cleanup"},
	{query: `CREATE INDEX IF NOT EXISTS idx_replay_session_leases_expiry ON replay_session_leases(expires_at)`, name: "idx_replay_session_leases_expiry"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_cluster_connections_name ON cluster_connections(name)`, name: "idx_cluster_connections_name"},
	{query: `CREATE INDEX IF NOT EXISTS idx_fleet_pools_cluster ON fleet_pools(cluster_id)`, name: "idx_fleet_pools_cluster"},
	{query: `CREATE INDEX IF NOT EXISTS idx_fleet_pools_domain ON fleet_pools(domain_id)`, name: "idx_fleet_pools_domain"},
	{query: `CREATE INDEX IF NOT EXISTS idx_domain_deployment_targets_cluster ON domain_deployment_targets(default_cluster_id)`, name: "idx_domain_deployment_targets_cluster"},
	{query: `CREATE INDEX IF NOT EXISTS idx_capacity_reservations_project_time ON capacity_reservations(project_id, start_at, end_at)`, name: "idx_capacity_reservations_project_time"},
	{query: `CREATE INDEX IF NOT EXISTS idx_capacity_reservations_bound_test ON capacity_reservations(bound_test_id)`, name: "idx_capacity_reservations_bound_test"},
	{query: `CREATE INDEX IF NOT EXISTS idx_tests_browser_baseline_inventory_v2 ON tests(` + browserBaselineProjectExpression + `, COALESCE(application_id, ''), COALESCE(scenario_id, ''), status, id)`, name: "idx_tests_browser_baseline_inventory_v2"},
	{query: `CREATE INDEX IF NOT EXISTS idx_tests_timeslot ON tests(timeslot_id)`, name: "idx_tests_timeslot"},
	{query: `CREATE INDEX IF NOT EXISTS idx_scenario_data_pool_bindings_pool ON scenario_data_pool_bindings(pool_id)`, name: "idx_scenario_data_pool_bindings_pool"},
	{query: `CREATE INDEX IF NOT EXISTS idx_shared_data_pools_project ON shared_data_pools(project_id)`, name: "idx_shared_data_pools_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_generator_metadata_pool ON generator_metadata(fleet_pool_id)`, name: "idx_generator_metadata_pool"},
	// One generator, one pool. The table's own UNIQUE(pool_id, generator_id) only
	// stops a duplicate row within a pool; this is what stops the same generator
	// being claimed by two pools — and therefore by two domains.
	//
	// PARTIAL on a non-empty generator_id: a member may legitimately be
	// identified by target alone (see "target or generator_id is required"), and
	// those rows all carry '' — a total index would treat every one of them as
	// the same generator and reject the second pool that has one.
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_fleet_pool_members_generator ON fleet_pool_members(generator_id) WHERE generator_id != ''`, name: "idx_fleet_pool_members_generator"},
	{query: `CREATE INDEX IF NOT EXISTS idx_provisioning_requests_pool ON provisioning_requests(fleet_pool_id)`, name: "idx_provisioning_requests_pool"},
	{query: `CREATE INDEX IF NOT EXISTS idx_provisioning_events_request ON provisioning_events(request_id)`, name: "idx_provisioning_events_request"},
	{query: `CREATE INDEX IF NOT EXISTS idx_threshold_incidents_project ON threshold_incidents(project_id, last_seen_at, id)`, name: "idx_threshold_incidents_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_threshold_incidents_active ON threshold_incidents(test_id, active)`, name: "idx_threshold_incidents_active"},
	{query: `CREATE INDEX IF NOT EXISTS idx_threshold_evaluations_project ON threshold_evaluations(project_id, evaluated_at)`, name: "idx_threshold_evaluations_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_fleet_alert_acks_acknowledged_at ON fleet_alert_acks(acknowledged_at)`, name: "idx_fleet_alert_acks_acknowledged_at"},
	{query: `CREATE INDEX IF NOT EXISTS idx_execution_plans_project ON execution_plans(project_id)`, name: "idx_execution_plans_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_execution_plan_runs_plan ON execution_plan_runs(plan_id)`, name: "idx_execution_plan_runs_plan"},
	{query: `CREATE INDEX IF NOT EXISTS idx_object_repositories_project ON object_repositories(project_id)`, name: "idx_object_repositories_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_correlation_rulesets_project ON correlation_rulesets(project_id)`, name: "idx_correlation_rulesets_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_monitoring_collectors_project ON monitoring_collectors(project_id)`, name: "idx_monitoring_collectors_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_grafana_dashboards_project ON grafana_dashboards(project_id)`, name: "idx_grafana_dashboards_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_dashboard_definitions_project ON dashboard_definitions(project_id)`, name: "idx_dashboard_definitions_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_dashboard_definition_revisions_project ON dashboard_definition_revisions(project_id)`, name: "idx_dashboard_definition_revisions_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_grafana_import_sessions_project_expiry ON grafana_import_sessions(project_id, expires_at)`, name: "idx_grafana_import_sessions_project_expiry"},
	{query: `CREATE INDEX IF NOT EXISTS idx_grafana_dashboard_snapshots_project ON grafana_dashboard_snapshots(project_id)`, name: "idx_grafana_dashboard_snapshots_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_reusable_blocks_project ON reusable_blocks(project_id)`, name: "idx_reusable_blocks_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_scenario_drafts_project ON scenario_drafts(project_id, updated_at)`, name: "idx_scenario_drafts_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_bruno_revisions_script_created ON bruno_source_revisions(script_id, created_at)`, name: "idx_bruno_revisions_script_created"},
	{query: `CREATE INDEX IF NOT EXISTS idx_bruno_revisions_project_active ON bruno_source_revisions(project_id, active_flag)`, name: "idx_bruno_revisions_project_active"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_bruno_revisions_one_active ON bruno_source_revisions(script_id, project_id) WHERE active_flag = 1`, name: "idx_bruno_revisions_one_active"},
	{query: `CREATE INDEX IF NOT EXISTS idx_bruno_native_batches_project_created ON bruno_native_import_batches(project_id, created_at)`, name: "idx_bruno_native_batches_project_created"},
	{query: `CREATE INDEX IF NOT EXISTS idx_direct_import_receipts_pending_lease ON direct_import_receipts(state, lease_expires_at)`, name: "idx_direct_import_receipts_pending_lease"},
	{query: `CREATE INDEX IF NOT EXISTS idx_project_secrets_project_updated ON project_secrets(project_id, updated_at)`, name: "idx_project_secrets_project_updated"},
	{query: `CREATE INDEX IF NOT EXISTS idx_project_secret_provider_metadata_project_updated ON project_secret_provider_metadata(project_id, updated_at)`, name: "idx_project_secret_provider_metadata_project_updated"},
	{query: `CREATE INDEX IF NOT EXISTS idx_protected_source_secret_sessions_expiry ON protected_source_secret_sessions(expires_at)`, name: "idx_protected_source_secret_sessions_expiry"},
	{query: `CREATE INDEX IF NOT EXISTS idx_protected_source_secret_sessions_project ON protected_source_secret_sessions(project_id)`, name: "idx_protected_source_secret_sessions_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_runtime_secret_attempts_expiry ON runtime_secret_provisioning_attempts(lease_expires_at)`, name: "idx_runtime_secret_attempts_expiry"},
	{query: `CREATE INDEX IF NOT EXISTS idx_runtime_secret_attempts_project ON runtime_secret_provisioning_attempts(project_id)`, name: "idx_runtime_secret_attempts_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_check_intents_updated ON github_check_intents(updated_at)`, name: "idx_github_check_intents_updated"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_check_intents_project ON github_check_intents(project_id)`, name: "idx_github_check_intents_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_check_links_test ON github_check_links(test_id)`, name: "idx_github_check_links_test"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_check_links_reconcile ON github_check_links(kind, updated_at)`, name: "idx_github_check_links_reconcile"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_script_sync_claims_expiry ON github_script_sync_claims(expires_at)`, name: "idx_github_script_sync_claims_expiry"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_script_sync_claims_project ON github_script_sync_claims(project_id)`, name: "idx_github_script_sync_claims_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_script_sync_target_claims_operation ON github_script_sync_target_claims(script_id, claim_id)`, name: "idx_github_script_sync_target_claims_operation"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_script_sync_target_claims_expiry ON github_script_sync_target_claims(expires_at)`, name: "idx_github_script_sync_target_claims_expiry"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_script_sync_target_claims_project ON github_script_sync_target_claims(project_id)`, name: "idx_github_script_sync_target_claims_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_script_sync_target_owners_script ON github_script_sync_target_owners(script_id)`, name: "idx_github_script_sync_target_owners_script"},
	{query: `CREATE INDEX IF NOT EXISTS idx_github_script_sync_target_owners_project ON github_script_sync_target_owners(project_id)`, name: "idx_github_script_sync_target_owners_project"},
	// audit_events and usage_accounting_snapshots grow unbounded on a long-lived
	// controller; index the hot ListAuditEvents path (ORDER BY created_at DESC plus
	// frequent project/actor filters) and the retention-prune scan.
	// On PostgreSQL idx_audit_events_created also carries insert_seq and id:
	// read backward it delivers ListAuditEvents' newest-first order, and
	// forward the retention batches' oldest-first order, with no sort.
	{query: `CREATE INDEX IF NOT EXISTS idx_audit_events_created ON audit_events(created_at)`, name: "idx_audit_events_created",
		postgres: `CREATE INDEX IF NOT EXISTS idx_audit_events_created ON audit_events(created_at, insert_seq NULLS FIRST, id)`},
	{query: `CREATE INDEX IF NOT EXISTS idx_audit_events_project_created ON audit_events(project_id, created_at)`, name: "idx_audit_events_project_created"},
	{query: `CREATE INDEX IF NOT EXISTS idx_audit_events_actor_created ON audit_events(actor_subject, created_at)`, name: "idx_audit_events_actor_created"},
	{query: `CREATE INDEX IF NOT EXISTS idx_audit_events_action_status_created ON audit_events(action, status, created_at)`, name: "idx_audit_events_action_status_created"},
	{query: `CREATE INDEX IF NOT EXISTS idx_audit_events_status_created ON audit_events(status, created_at)`, name: "idx_audit_events_status_created"},
	{query: `CREATE INDEX IF NOT EXISTS idx_audit_events_resource_created ON audit_events(resource_type, resource_id, created_at)`, name: "idx_audit_events_resource_created"},
	{query: `CREATE INDEX IF NOT EXISTS idx_usage_snapshots_created ON usage_accounting_snapshots(created_at)`, name: "idx_usage_snapshots_created"},
	{query: `CREATE INDEX IF NOT EXISTS idx_usage_snapshots_project_created ON usage_accounting_snapshots(project_id, created_at)`, name: "idx_usage_snapshots_project_created"},
	{query: `CREATE INDEX IF NOT EXISTS idx_rca_analyses_test_digest ON rca_analyses(test_id, input_digest)`, name: "idx_rca_analyses_test_digest"},
	{query: `CREATE INDEX IF NOT EXISTS idx_rca_analyses_claim ON rca_analyses(state, lease_expires_at)`, name: "idx_rca_analyses_claim"},
	{query: `CREATE INDEX IF NOT EXISTS idx_rca_critiques_analysis ON rca_critiques(analysis_id, created_at)`, name: "idx_rca_critiques_analysis"},
	{query: `CREATE INDEX IF NOT EXISTS idx_authoring_mutation_receipts_resource ON authoring_mutation_receipts(resource_type, resource_id)`, name: "idx_authoring_mutation_receipts_resource"},
	{query: `CREATE INDEX IF NOT EXISTS idx_authoring_mutation_receipts_unscrubbed_expiry ON authoring_mutation_receipts(expires_at) WHERE request_digest <> ''`, name: "idx_authoring_mutation_receipts_unscrubbed_expiry"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_feature_evaluation_jobs_key ON feature_evaluation_jobs(project_id, actor, kind, idempotency_key_hash) WHERE idempotency_key_hash <> ''`, name: "idx_feature_evaluation_jobs_key"},
	{query: `CREATE INDEX IF NOT EXISTS idx_feature_evaluation_jobs_claim ON feature_evaluation_jobs(state, created_at)`, name: "idx_feature_evaluation_jobs_claim"},
	{query: `CREATE INDEX IF NOT EXISTS idx_feature_evaluation_jobs_project ON feature_evaluation_jobs(project_id, created_at)`, name: "idx_feature_evaluation_jobs_project"},
	{query: `CREATE INDEX IF NOT EXISTS idx_feature_evaluation_jobs_subject ON feature_evaluation_jobs(project_id, kind, subject_id, created_at)`, name: "idx_feature_evaluation_jobs_subject"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_feature_acceptance_records_seq ON feature_acceptance_records(seq) WHERE seq > 0`, name: "idx_feature_acceptance_records_seq"},
	{query: `CREATE INDEX IF NOT EXISTS idx_feature_acceptance_records_subject ON feature_acceptance_records(requirement_id, feature, recorded_at)`, name: "idx_feature_acceptance_records_subject"},
	{query: `CREATE UNIQUE INDEX IF NOT EXISTS idx_script_debug_runs_source_session ON script_debug_runs(source_session_id)`, name: "idx_script_debug_runs_source_session"},
	{query: `CREATE INDEX IF NOT EXISTS idx_script_debug_runs_script_created ON script_debug_runs(script_id, created_at)`, name: "idx_script_debug_runs_script_created"},
	{query: `CREATE INDEX IF NOT EXISTS idx_script_debug_runs_expires ON script_debug_runs(expires_at)`, name: "idx_script_debug_runs_expires"},
}

// init opens the database for this build (data-model remediation WP3.1,
// schema_baseline.go). It reads the catalog and the schema_migrations ledger
// before any statement that changes anything, then:
//
//   - an empty database (no APEX Load table, in the configured schema on
//     PostgreSQL) gets the baseline, built in one transaction;
//   - a database at the baseline gets no DDL, only the checks and row repairs
//     of startAtBaseline;
//   - anything else is refused (ErrSchemaStartRefused) and left unchanged.
//
// On PostgreSQL it runs on the session that holds the initialization lock
// (initializePostgres), so concurrent controllers build one baseline.
func (s *SQLiteStore) init() error {
	s.beginSchemaBoot()
	defer s.endSchemaBoot()
	// On PostgreSQL every step can wait on a lock a running controller holds;
	// run retries a step that hit the initialization session's lock_timeout.
	run := s.retrySchemaLockTimeout
	var start schemaStart
	if err := run("schema_migrations", func() error {
		var err error
		start, err = s.inspectSchemaStart()
		return err
	}); err != nil {
		return err
	}
	switch start {
	case schemaStartEmpty:
		// A lock timeout rolls the whole build back, so it is retried whole.
		// A concurrent start that built the baseline first leaves this one
		// a database at the baseline, perhaps with migrations pending.
		err := run("baseline", s.buildBaseline)
		concurrent := errors.Is(err, errBaselineBuiltConcurrently)
		if concurrent {
			err = nil
		} else if err == nil {
			s.boot.freshInstall = true
		}
		if err != nil {
			return err
		}
		// The registry's migrations follow the baseline, each in its own
		// transaction (WP3.2); a fresh database ends at the newest.
		applied, err := s.migratePending()
		if err != nil {
			return err
		}
		// The build ran the every-start steps itself; they run again only
		// when something changed the database since.
		if concurrent || applied > 0 {
			if err := s.startAtBaseline(); err != nil {
				return err
			}
		}
	case schemaStartPending:
		// The baseline plus a prefix of the registry: migrate, never refuse.
		if _, err := s.migratePending(); err != nil {
			return err
		}
		if err := s.startAtBaseline(); err != nil {
			return err
		}
	case schemaStartAtBaseline:
		if err := s.startAtBaseline(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("schema start state %d is not handled", start)
	}
	// TimescaleDB is optional configuration, not part of the baseline: it is
	// set up on the first start with it enabled and is a catalog read after.
	if err := run("timescaledb", s.applyTimescaleDB); err != nil {
		return err
	}
	// Index work for the online builder, then the comparison with the
	// golden catalog (and, in repair mode, the repairs). On an up-to-date
	// restart neither issues a statement beyond the catalog init() read.
	if err := s.queueOnlineSchemaWork(); err != nil {
		return err
	}
	s.verifySchemaAgainstGolden()
	// A revision-tracking function repair mode was to re-create and could
	// not refuses the start after all.
	return s.requireTrackingFunctions()
}

// migratePending runs the pending migrations (a store that may not write
// was refused by inspectSchemaStart already). On a database that existed, a
// repair-mode start first re-creates what the baseline lacks (a dropped
// revision-tracking function a migration's writes would need, say).
func (s *SQLiteStore) migratePending() (int, error) {
	if s.boot.repair && !s.boot.freshInstall && len(s.boot.pendingMigrations) > 0 {
		live, err := s.bootCatalog()
		if err != nil {
			return 0, fmt.Errorf("read schema catalog: %w", err)
		}
		if s.repairSchema(live) {
			s.schemaChanged()
		}
	}
	return s.runPendingSchemaMigrations()
}

// mayNotApplyMigrations reports whether the store may not write at all (a
// read-only SQLite file or open; a PostgreSQL standby, read-only session or
// login that may only read), and why.
func (s *SQLiteStore) mayNotApplyMigrations() (bool, string, error) {
	if s.db.dialect == storeDialectPostgres {
		mayWrite, reason, err := s.postgresMayWriteRows()
		return !mayWrite, reason, err
	}
	if s.readOnlyOpen {
		return true, "the database is opened read-only", nil
	}
	return false, "", nil
}

// backfillKubernetesExecutionTargets transactionally projects every legacy
// cluster connection into the provider-neutral placement model, then binds
// existing pools and domain defaults to that projection. Deterministic IDs and
// ON CONFLICT make reopening a database after an interrupted migration safe.
// It runs on every start (startAtBaseline): creating a cluster connection,
// binding a pool to a cluster or setting a domain's default cluster at runtime
// does not project the execution target, and this is the only thing that does
// (CreateClusterConnection in sqlite_cluster_connections.go; the pool and
// domain-target handlers in pkg/api).
func (s *SQLiteStore) backfillKubernetesExecutionTargets() error {
	type legacyCluster struct {
		id, name, description, kind, region string
		createdAt, updatedAt                time.Time
	}
	rows, err := s.db.Query(`SELECT id, name, COALESCE(description, ''), kind,
		COALESCE(aws_region, ''), created_at, updated_at FROM cluster_connections ORDER BY id`)
	if err != nil {
		return fmt.Errorf("list legacy clusters for execution-target backfill: %w", err)
	}
	// Idempotent belt-and-braces: the explicit Close below is kept because it
	// surfaces the Close error, which a bare defer discards. The defer covers
	// the paths that never reach it — notably a panic in a scan helper, which
	// the controller recovers, pinning this connection for the process's life.
	defer rows.Close()
	clusters := make([]legacyCluster, 0)
	for rows.Next() {
		var cluster legacyCluster
		if err := rows.Scan(&cluster.id, &cluster.name, &cluster.description, &cluster.kind,
			&cluster.region, &cluster.createdAt, &cluster.updatedAt); err != nil {
			rows.Close()
			return err
		}
		clusters = append(clusters, cluster)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	targetIDs := make([]string, len(clusters))
	for i, cluster := range clusters {
		targetIDs[i] = uuid.NewSHA1(uuid.NameSpaceURL, []byte("apexload:execution-target:kubernetes:"+cluster.id)).String()
	}
	pending, err := s.kubernetesExecutionTargetBackfillPending(targetIDs)
	if err != nil {
		return err
	}
	if !pending {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	capabilities := marshalJSONOrDefault(TargetCapabilities{CanScale: true, CanReachDirectly: true}, "{}")
	for i, cluster := range clusters {
		targetID := targetIDs[i]
		if _, err := tx.Exec(`INSERT INTO execution_targets (
			id, name, description, kind, cluster_connection_id, region, connectivity_mode,
			standing_owner, burst_owner, archive_mode, spec_json, runtime_profiles_json,
			capabilities_json, status, labels_json, created_at, updated_at)
			VALUES (?, ?, ?, 'kubernetes', ?, ?, 'direct', 'apex', 'disabled', 'controller_pull', '{}', '[]', ?, 'active', '', ?, ?)
			ON CONFLICT(id) DO NOTHING`, targetID, cluster.name, cluster.description, cluster.id,
			cluster.region, capabilities, cluster.createdAt, cluster.updatedAt); err != nil {
			return fmt.Errorf("backfill execution target for cluster %s: %w", cluster.id, err)
		}
	}
	if _, err := tx.Exec(`UPDATE fleet_pools SET execution_target_id = (
		SELECT id FROM execution_targets WHERE execution_targets.cluster_connection_id = fleet_pools.cluster_id
	) WHERE TRIM(COALESCE(execution_target_id, '')) = '' AND TRIM(COALESCE(cluster_id, '')) != ''`); err != nil {
		return fmt.Errorf("backfill fleet-pool execution targets: %w", err)
	}
	if _, err := tx.Exec(`UPDATE domain_deployment_targets SET default_execution_target_id = (
		SELECT id FROM execution_targets WHERE execution_targets.cluster_connection_id = domain_deployment_targets.default_cluster_id
	) WHERE default_execution_target_id IS NULL AND default_cluster_id IS NOT NULL`); err != nil {
		return fmt.Errorf("backfill domain default execution targets: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO domain_execution_target_allowlist (domain_id, execution_target_id)
		SELECT domain_id, default_execution_target_id FROM domain_deployment_targets
		WHERE default_execution_target_id IS NOT NULL
		ON CONFLICT(domain_id, execution_target_id) DO NOTHING`); err != nil {
		return fmt.Errorf("backfill domain execution-target allowlists: %w", err)
	}
	return tx.Commit()
}

// kubernetesExecutionTargetBackfillPending reports, in one read, whether any
// statement of backfillKubernetesExecutionTargets would change a row: a
// cluster's projected target is missing, or a row matches the WHERE clause of
// one of its three binding statements. When none does, the transaction is
// skipped; the statements are unchanged when one does.
func (s *SQLiteStore) kubernetesExecutionTargetBackfillPending(targetIDs []string) (bool, error) {
	query := `SELECT EXISTS (SELECT 1 FROM fleet_pools
			WHERE TRIM(COALESCE(execution_target_id, '')) = '' AND TRIM(COALESCE(cluster_id, '')) != '')
		OR EXISTS (SELECT 1 FROM domain_deployment_targets
			WHERE default_execution_target_id IS NULL AND default_cluster_id IS NOT NULL)
		OR EXISTS (SELECT 1 FROM domain_deployment_targets AS target
			WHERE target.default_execution_target_id IS NOT NULL AND NOT EXISTS (
				SELECT 1 FROM domain_execution_target_allowlist AS allowed
				WHERE allowed.domain_id = target.domain_id AND allowed.execution_target_id = target.default_execution_target_id))`
	args := make([]any, 0, len(targetIDs)+1)
	if len(targetIDs) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(targetIDs)), ", ")
		query += ` OR (SELECT COUNT(*) FROM execution_targets WHERE id IN (` + placeholders + `)) < ?`
		for _, id := range targetIDs {
			args = append(args, id)
		}
		args = append(args, len(targetIDs))
	}
	var pending bool
	if err := s.db.QueryRow(query, args...).Scan(&pending); err != nil {
		return false, fmt.Errorf("inspect execution-target backfill: %w", err)
	}
	return pending, nil
}

// timescaleExtensionSchemaPlaceholder stands, in timescaleSetupStatements,
// for the schema the timescaledb extension lives in. The extension is
// database-wide and may live in another tenant's schema, where an
// unqualified create_hypertable would not resolve through this schema's
// search_path; applyTimescaleDB reads it from pg_extension.
const timescaleExtensionSchemaPlaceholder = "{timescaledb_schema}"

func timescaleSetupStatements(tables []timescaleHypertable) []string {
	statements := []string{`CREATE EXTENSION IF NOT EXISTS timescaledb`}
	for _, ht := range tables {
		statements = append(statements, fmt.Sprintf(
			`SELECT %s.create_hypertable('%s', '%s', if_not_exists => TRUE, migrate_data => TRUE)`,
			timescaleExtensionSchemaPlaceholder, ht.table, ht.timeColumn,
		))
	}
	return statements
}

// timescaleSetupCurrent reports whether the extension is installed and every
// configured table is already a hypertable in the current schema, in which
// case CREATE EXTENSION IF NOT EXISTS and create_hypertable(...,
// if_not_exists => TRUE) would both do nothing. It reads pg_extension, then,
// only when the extension exists (its views do not exist otherwise),
// timescaledb_information.hypertables. Unverified against a live TimescaleDB:
// the integration database has no TimescaleDB, so only the decision
// (timescaleSetupNeeded) is tested.
func (s *SQLiteStore) timescaleSetupCurrent() (bool, error) {
	var installed bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'timescaledb')`).Scan(&installed); err != nil {
		return false, err
	}
	if !installed {
		return false, nil
	}
	rows, err := s.db.Query(`SELECT hypertable_name FROM timescaledb_information.hypertables WHERE hypertable_schema = current_schema()`)
	if err != nil {
		return false, err
	}
	hypertables := map[string]bool{}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		hypertables[name] = true
		return nil
	}); err != nil {
		return false, err
	}
	return !timescaleSetupNeeded(installed, hypertables, timescaleHypertables), nil
}

// timescaleSetupNeeded is the decision timescaleSetupCurrent makes: setup
// runs unless the extension is installed and every configured table is a
// hypertable. create_hypertable's if_not_exists tests the table alone, so a
// table already listed needs nothing.
func timescaleSetupNeeded(installed bool, hypertables map[string]bool, configured []timescaleHypertable) bool {
	if !installed {
		return true
	}
	for _, table := range configured {
		if !hypertables[table.table] {
			return true
		}
	}
	return false
}

func (s *SQLiteStore) applyTimescaleDB() error {
	if !s.timescaleDB || s.db == nil || s.db.dialect != storeDialectPostgres {
		return nil
	}
	current, err := s.timescaleSetupCurrent()
	if err != nil {
		return fmt.Errorf("inspect TimescaleDB setup: %w", err)
	}
	if current {
		return nil
	}
	extensionSchema := ""
	for i, stmt := range timescaleSetupStatements(timescaleHypertables) {
		if i > 0 && extensionSchema == "" {
			if err := s.db.QueryRow(`SELECT quote_ident(n.nspname) FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'timescaledb'`).Scan(&extensionSchema); err != nil {
				return fmt.Errorf("find the timescaledb extension's schema: %w", err)
			}
		}
		stmt = strings.ReplaceAll(stmt, timescaleExtensionSchemaPlaceholder, extensionSchema)
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("failed to apply TimescaleDB setup (%q): %w", stmt, err)
		}
		// Hypertables get indexes and triggers of TimescaleDB's own.
		s.schemaChanged()
	}
	return nil
}

func (s *SQLiteStore) ensureDefaultDomainHierarchy() error {
	// Each insert below is INSERT OR IGNORE by primary key; when all three
	// rows and the default project exist, every one of them (and the default
	// project's insert in ensureDefaultProject) is a no-op, so one read
	// replaces the four writes.
	var present bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM domains WHERE id = ?)
		AND EXISTS (SELECT 1 FROM application_repositories WHERE id = ?)
		AND EXISTS (SELECT 1 FROM repository_categories WHERE id = ?)
		AND EXISTS (SELECT 1 FROM projects WHERE id = ?)`,
		DefaultDomainID, DefaultApplicationRepositoryID, DefaultRepositoryCategoryID, DefaultProjectID).Scan(&present); err != nil {
		return fmt.Errorf("inspect default domain hierarchy: %w", err)
	}
	if s.boot != nil {
		s.boot.defaultHierarchyPresent = present
	}
	if present {
		return nil
	}
	now := time.Now()
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO domains (id, name, description, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, DefaultDomainID, "Default Domain", "Default migrated APEX Load domain.", now, now); err != nil {
		return fmt.Errorf("failed to create default domain: %w", err)
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO application_repositories (id, domain_id, name, description, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`, DefaultApplicationRepositoryID, DefaultDomainID, "Application Repository", "Default migrated application repository.", now, now); err != nil {
		return fmt.Errorf("failed to create default application repository: %w", err)
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO repository_categories (id, domain_id, repository_id, name, description, sort_order, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, DefaultRepositoryCategoryID, DefaultDomainID, DefaultApplicationRepositoryID, "Uncategorized", "Default category for migrated projects.", 0, now, now); err != nil {
		return fmt.Errorf("failed to create default repository category: %w", err)
	}
	return nil
}

func (s *SQLiteStore) ensureDefaultProject() error {
	if s.boot == nil || !s.boot.defaultHierarchyPresent {
		now := time.Now()
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO projects (id, domain_id, category_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`, DefaultProjectID, DefaultDomainID, DefaultRepositoryCategoryID, "Unassigned", now, now); err != nil {
			return fmt.Errorf("failed to create default project: %w", err)
		}
	}
	return nil
}

// LegacyApplicationIDForProject is the project's own legacy application: the
// bare ID in the default project, suffixed with a hash of the project elsewhere.
func LegacyApplicationIDForProject(projectID string) string { return legacyApplicationID(projectID) }

// LegacyReleaseIDForProject is the project's own legacy release.
func LegacyReleaseIDForProject(projectID string) string { return legacyReleaseID(projectID) }

func legacyApplicationID(projectID string) string {
	projectID = normalizeProjectID(projectID)
	if projectID == DefaultProjectID {
		return LegacyApplicationID
	}
	sum := sha1.Sum([]byte(projectID))
	return LegacyApplicationID + "-" + hex.EncodeToString(sum[:])[:12]
}

func legacyReleaseID(projectID string) string {
	projectID = normalizeProjectID(projectID)
	if projectID == DefaultProjectID {
		return LegacyReleaseID
	}
	sum := sha1.Sum([]byte(projectID))
	return LegacyReleaseID + "-" + hex.EncodeToString(sum[:])[:12]
}

// ensureLegacyProjectHierarchyTx provisions the deterministic compatibility
// hierarchy for one project inside the caller's transaction. Keeping this in
// the project write transaction means a newly-created project is never visible
// without the application and release used by legacy/unscoped records.
func ensureLegacyProjectHierarchyTx(tx *storeTx, projectID string, now time.Time) error {
	projectID = normalizeProjectID(projectID)
	applicationID := legacyApplicationID(projectID)
	releaseID := legacyReleaseID(projectID)
	if _, err := tx.Exec(`INSERT OR IGNORE INTO applications (id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, applicationID, projectID, "Legacy", now, now); err != nil {
		return fmt.Errorf("create legacy application for project %s: %w", projectID, err)
	}
	var applicationProjectID string
	if err := tx.QueryRow(`SELECT project_id FROM applications WHERE id = ?`, applicationID).Scan(&applicationProjectID); err != nil {
		return fmt.Errorf("validate legacy application %s for project %s: %w", applicationID, projectID, err)
	}
	applicationProjectID = normalizeProjectID(applicationProjectID)
	if applicationProjectID != projectID {
		return fmt.Errorf("legacy application %q belongs to project %q, not %q", applicationID, applicationProjectID, projectID)
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO releases (id, application_id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`, releaseID, applicationID, projectID, "Imported Legacy", now, now); err != nil {
		return fmt.Errorf("create legacy release for project %s: %w", projectID, err)
	}
	var releaseApplicationID, releaseProjectID string
	var releaseArchivedAt *time.Time
	if err := tx.QueryRow(`SELECT application_id, project_id, archived_at FROM releases WHERE id = ?`, releaseID).
		Scan(&releaseApplicationID, &releaseProjectID, &releaseArchivedAt); err != nil {
		return fmt.Errorf("validate legacy release %s for project %s: %w", releaseID, projectID, err)
	}
	releaseProjectID = normalizeProjectID(releaseProjectID)
	if releaseApplicationID != applicationID || releaseProjectID != projectID {
		return fmt.Errorf("legacy release %q belongs to application %q in project %q, not application %q in project %q", releaseID, releaseApplicationID, releaseProjectID, applicationID, projectID)
	}
	if releaseArchivedAt != nil {
		return fmt.Errorf("legacy release %q is archived", releaseID)
	}
	return nil
}

// ensureLegacyApplication seeds the default project's legacy application and
// release when the baseline is built; CreateProjectWithLegacyHierarchy
// provisions every later project's own in its transaction.
func (s *SQLiteStore) ensureLegacyApplication() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureLegacyProjectHierarchyTx(tx, DefaultProjectID, time.Now()); err != nil {
		return err
	}
	return tx.Commit()
}
