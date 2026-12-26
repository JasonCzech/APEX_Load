# WP2.2 — Execution Lease Name & Leader Predicate Classification

Every non-test call site in `pkg/api` and `pkg/storage` referencing `ExecutionLeaseName`, `executionLeaseName`, `isExecutionLeader`, `isPrimaryExecutionLeader`, `holdsExecutionLeadership`, `requireExecutionLeader`, `requirePrimaryExecutionLeader`, or `requireScaleOutPrimaryLeader` is classified below by scope:

- **`primary`**: slot `0` (`controller-execution-leader`) only — global orchestration, quota, fleet/pool admin, schedules, CI checks, retention/cleanup sweeps, proxy recorder (`P6`), and prepared starts (`A4`).
- **`slot`**: bound to the active instance's held execution slot (`0` or `>= 1`), gated in Phase 2 to slot `0` where run execution is not yet enabled on worker slots.
- **`session`**: interactive replay/debug/browser-recording session lifecycle (hosted on `0` or worker slot `>= 1` via `executionOperationContext`).
- **`infra`**: lease plumbing / observation / test-runner leadership abstraction itself.

| File | Symbols | Classification | Notes |
| --- | --- | --- | --- |
| `pkg/api/active_endpoint.go` | `isExecutionLeader`, `isPrimaryExecutionLeader` | `primary` | Slot 0 `apexload-controller-active` EndpointSlice publisher (`isPrimaryExecutionLeader`) and `/api/v1/system/execution-readiness` readiness gate (`isExecutionLeader`). |
| `pkg/api/archive_browser_har.go` | `executionLeaseName` | `slot` | Slot-scoped browser HAR archive write fence. |
| `pkg/api/archive_cleanup_outbox.go` | `isPrimaryExecutionLeader` | `primary` | Global archive cleanup outbox worker. |
| `pkg/api/archive_collection_cache.go` | `executionLeaseName` | `slot` | Slot-fenced archive collection state. |
| `pkg/api/archive_collection_cache_cleanup.go` | `isExecutionLeader` | `slot` | Collection cache retirement scoped to held slot root (`WP3.3`). |
| `pkg/api/archive_collection_retry.go` | `executionLeaseName`, `isExecutionLeader` | `slot` | Retry loop checks slot ownership per run. |
| `pkg/api/archive_finalization_identity.go` | `executionLeaseName` | `slot` | Fenced finalization identity write. |
| `pkg/api/archive_finalization_outbox.go` | `executionLeaseName`, `isExecutionLeader` | `slot` | Active-slot outbox worker processes own active-window archives; delete/fail helpers pass `tr.executionLeaseName()`. |
| `pkg/api/archive_manifest_preparation.go` | `executionLeaseName` | `slot` | With scale-out, the archive finalization manifest preparation is fenced by the held slot's lease (`tr.executionLeaseName()`) and the job's slot ownership, like the job's other writes (`SO-31`); a refused fence is lease loss. Without scale-out it stays the token-only write. |
| `pkg/api/archive_orphan_recovery.go` | `executionLeaseName`, `isExecutionLeader` | `slot` | Orphan archive recovery scoped to held slot (`WP3.3`). |
| `pkg/api/archive_producer_intent.go` | `executionLeaseName` | `slot` | Producer archive finalization intent fenced under held execution slot (`SO-31`). |
| `pkg/api/archive_published_recovery.go` | `isExecutionLeader` | `slot` | Published archive recovery scoped to held slot. |
| `pkg/api/archive_retention.go` | `executionLeaseName`, `isPrimaryExecutionLeader`, `requirePrimaryExecutionLeader` | `primary` | Installation-wide retention policy enforcement with slot-0 fenced outbox cancellation (`WP3.3`). |
| `pkg/api/archive_source_retention.go` | `isExecutionLeader` | `slot` | Published archive source retirement scoped to own slot and idle retired slots (`WP3.3`). |
| `pkg/api/capacity_operation_owner.go` | `executionLeaseName`, `holdsExecutionLeadership` | `slot` | Capacity operation owner claim fenced by holding slot. |
| `pkg/api/capacity_operations.go` | `executionLeaseName`, `holdsExecutionLeadership` | `slot` | Capacity operation worker scoped and fenced by held slot. |
| `pkg/api/ci_checks.go` | `isPrimaryExecutionLeader` | `primary` | Global GitHub CI check synchronization loop. |
| `pkg/api/ci_check_summaries.go` | `isPrimaryExecutionLeader` | `primary` | Summary-only refresh of completed GitHub Checks once a run's root-cause analysis finishes; runs beside the global CI check loop on slot 0. |
| `pkg/api/ci_recovery.go` | `holdsExecutionLeadership` | `slot` | Queued CI recovery scoped to own slot in `WP3.1`. |
| `pkg/api/ci_runs.go` | `requireExecutionLeader`, `requirePrimaryExecutionLeader` | `primary` / `slot` | `POST /api/v1/ci/runs` is `primary`; `POST /api/v1/ci/runs/{id}/abort` is `run` (`slot` via test). |
| `pkg/api/deployment_lease_fence.go` | `executionLeaseName` | `slot` | Fenced deployment/test writes carry held slot lease name. |
| `pkg/api/distributed_archive.go` | `executionLeaseName`, `isExecutionLeader` | `slot` | Distributed generator archive collection scoped to owning slot (`isExecutionLeader`); with scale-out, the reset of a failed staging attempt's accepted evidence receipts is fenced by the held slot's lease (`tr.executionLeaseName()`) and the run's archive-work slot (its own slot's rows, or for slot 0 a dead worker's terminal rows it adopts). |
| `pkg/api/distributed_control.go` | `isExecutionLeader` | `slot` | Distributed run control gated by active slot leadership. |
| `pkg/api/distributed_execution_backend.go` | `executionLeaseName`, `isExecutionLeader` | `slot` | Generator capacity/control under owning slot term. |
| `pkg/api/distributed_resilience.go` | `executionLeaseName` | `slot` | Generator resilience checkpoint fenced by held slot. |
| `pkg/api/distributed_stream.go` | `isExecutionLeader` | `slot` | Streaming run execution metric/event loop on owning slot. |
| `pkg/api/dynatrace_ingestion.go` | `executionLeaseName` | `slot` | Per-run Dynatrace metric ingestion fenced by owning slot. |
| `pkg/api/dynatrace_native.go` | `executionLeaseName`, `isPrimaryExecutionLeader` | `primary` | Global Dynatrace inspection / config check on slot 0. |
| `pkg/api/dynatrace_trace_correlation.go` | `executionLeaseName` | `slot` | Per-run Dynatrace trace correlation fenced by owning slot. |
| `pkg/api/elastic_cleanup.go` | `executionLeaseName`, `isExecutionLeader`, `isPrimaryExecutionLeader` | `slot-local` / `primary` | Slot-scoped direct Elastic continuation cleanup per admitted slot leader; global inspection cleanup on primary slot 0. |
| `pkg/api/elastic_inspections.go` | `isPrimaryExecutionLeader` | `primary` | Elastic telemetry connection inspection on slot 0. |
| `pkg/api/elastic_monitoring.go` | `executionLeaseName` | `slot` | Per-run Elastic monitoring loop fenced by owning slot. |
| `pkg/api/entra_graph.go` | `executionLeaseName` | `primary` | Global Entra Graph group membership refresh fenced on slot 0 (`runnerExecutionSlot() == 0` guard in loop). |
| `pkg/api/execution_leadership.go` | `ExecutionLeaseName`, `executionLeaseName` | `infra` | Multi-slot lease contender (`0..maxSlots-1`) & local deadline provider. |
| `pkg/api/execution_lease_observation.go` | `ExecutionLeaseName`, `isExecutionLeader` | `infra` | Primary lease observation for `/api/v1/system/execution-readiness` and Prometheus metrics. |
| `pkg/api/execution_plan_activity.go` | `isExecutionLeader` | `slot` | Plan-triggered test control gated by execution slot ownership. |
| `pkg/api/execution_plan_fencing.go` | `executionLeaseName` | `infra` | `executionLeaseTerm` capture and durable state check per lease name. |
| `pkg/api/execution_plan_orchestrator.go` | `executionLeaseName`, `isPrimaryExecutionLeader` | `primary` | Global execution plan orchestration on slot 0. |
| `pkg/api/execution_plan_recovery.go` | `holdsExecutionLeadership`, `isExecutionLeader` | `primary` | Execution plan recovery on slot 0. |
| `pkg/api/execution_plan_scheduler.go` | `executionLeaseName` | `primary` | Scheduled execution plan dispatches fenced by slot 0. |
| `pkg/api/execution_recovery.go` | `isExecutionLeader`, `holdsExecutionLeadership` | `infra` / `slot` | Slot-scoped takeover test and capacity sweep recovery (`WP3.1`/`WP3.3`). The hold of a slot's runs while slot 0's generator names are unverified requires the held slot's lease. |
| `pkg/api/generator_gateway.go` | `holdsExecutionLeadership` | `slot` | Reverse generator gateway validates `target.ExecutionSlot == ownSlot`, `pool.ExecutionSlot == ownSlot`, and `ClaimReverseGeneratorIdentityIfTargetExists` (`WP3.4`). |
| `pkg/api/generator_pod_watcher.go` | `isExecutionLeader` | `primary` / `slot` | Pod termination watcher checks slot leadership under held execution slot. |
| `pkg/api/goal_throughput_cap.go` | `isExecutionLeader` | `slot` | Post-retirement VUser and quota reconciliation for distributed goal shards scoped to owning execution slot. |
| `pkg/api/handlers.go` | `holdsExecutionLeadership`, `isExecutionLeader`, `requireExecutionLeader`, `requirePrimaryExecutionLeader`, `requireScaleOutPrimaryLeader` | `primary` / `slot` | `handleCreateTest` -> `primary` (`requirePrimaryExecutionLeader`); scale-out system settings -> `requireScaleOutPrimaryLeader`; per-run controls -> `slot` (`run` route class). |
| `pkg/api/handlers_browser_recorder.go` | `isPrimaryExecutionLeader` | `primary` | Primary slot-0 cross-slot fan-out listing of live peer browser-recording sessions (`listPeerBrowserRecordings`). |
| `pkg/api/handlers_browser_replay.go` | `requireExecutionLeader` | `session` | Browser replay session start/control allowed on accepting slot (`0` or `>= 1`). |
| `pkg/api/handlers_cluster_connections.go` | `requireScaleOutPrimaryLeader` | `primary` | Cluster connection CRUD/test/delete gated on slot 0 in scale-out mode (`CreateClusterConnectionIfLeaseHeld`, `UpdateClusterConnectionIfUnchangedIfLeaseHeld`, `UpdateClusterConnectionHealthIfLeaseHeld`, `DeleteClusterConnectionIfLeaseHeld`, `WP3.3`). |
| `pkg/api/handlers_compute_connections.go` | `requireScaleOutPrimaryLeader` | `primary` | Cloud connection and execution target CRUD/test/delete gated on slot 0 in scale-out mode (`WP3.3`). |
| `pkg/api/handlers_compute_discovery.go` | `requireScaleOutPrimaryLeader` | `primary` | Cloud connection test/health update gated on slot 0 in scale-out mode (`UpdateCloudConnectionHealthIfLeaseHeld`). |
| `pkg/api/handlers_deployment_lease.go` | `isPrimaryExecutionLeader` | `primary` | Deployment lease release wakes pending queue promotion locally on Primary slot 0 (or sends `promotion-wake` to slot 0). |
| `pkg/api/handlers_domain_deployment_target.go` | `requireScaleOutPrimaryLeader` | `primary` | Domain deployment target update/delete gated on slot 0 in scale-out mode (`UpsertDomainDeploymentTargetIfUnchangedIfLeaseHeld`, `DeleteDomainDeploymentTargetIfLeaseHeld`). |
| `pkg/api/handlers_database_orphans.go` | `isPrimaryExecutionLeader` | `primary` | Database orphan inspection/cleanup on slot 0. |
| `pkg/api/handlers_execution_plan_approvals.go` | `requireScaleOutPrimaryLeader` | `primary` | Execution plan approvals on slot 0 in scale-out mode; without scale-out the service's lease term decides, as before. |
| `pkg/api/handlers_execution_plan_schedules.go` | `requireScaleOutPrimaryLeader` | `primary` | Execution plan schedule CRUD on slot 0 in scale-out mode; without scale-out the service's lease term decides, as before. |
| `pkg/api/handlers_execution_plans.go` | `requirePrimaryExecutionLeader` | `primary` | Execution plan CRUD and control on slot 0. |
| `pkg/api/handlers_fleet.go` | `isPrimaryExecutionLeader`, `requireExecutionLeader`, `requirePrimaryExecutionLeader` | `primary` / `slot` | Pool list & fleet alerts (`isPrimaryExecutionLeader` / `requirePrimaryExecutionLeader`); pool allocation preflight (`requireExecutionLeader`). |
| `pkg/api/handlers_fleet_allocation.go` | `requirePrimaryExecutionLeader` | `primary` | Fleet capacity allocation API on slot 0. |
| `pkg/api/handlers_fleet_management.go` | `executionLeaseName`, `holdsExecutionLeadership`, `requireExecutionLeader`, `requirePrimaryExecutionLeader` | `primary` / `slot` | Pool/generator CRUD (`requirePrimaryExecutionLeader`) and slot-fenced provisioning/capacity handlers (`requireExecutionLeader`, `executionLeaseName`, `holdsExecutionLeadership`). |
| `pkg/api/handlers_live_tables.go` | `isExecutionLeader`, `requireExecutionLeader` | `slot` | Terminal run live-table finalization on owning slot or slot 0 dead-worker adoption. |
| `pkg/api/handlers_live_transactions.go` | `requireExecutionLeader` | `slot` | Active live transaction detail read gated to owning slot. |
| `pkg/api/handlers_projects.go` | `executionLeaseName`, `isExecutionLeader`, `isPrimaryExecutionLeader`, `requirePrimaryExecutionLeader` | `primary` | Project delete (`DeleteProjectIfLeaseHeld`) and live table routes gated to slot 0 (`A4`). |
| `pkg/api/handlers_recorder.go` | `requireScaleOutPrimaryLeader` | `primary` | Proxy recorder start pinned to slot 0 in scale-out mode (`P6`); HA without scale-out and the standalone bridge are unaffected. |
| `pkg/api/handlers_recorder_import.go` | `requireExecutionLeader` | `session` | Recorder conversion replay allowed on held slot. |
| `pkg/api/handlers_replay.go` | `requireExecutionLeader` | `session` | Scripted HTTP replay allowed on held slot (`0` or `>= 1`). |
| `pkg/api/handlers_schedule_occurrence_resolution.go` | `requirePrimaryExecutionLeader` | `primary` | Schedule occurrence resolution on slot 0. |
| `pkg/api/goal_calibration_authoring.go` | `requireExecutionLeader` | `session` | Goal-worksheet calibration probe, like the script debugger: a short rate-capped run allowed on a held slot (`0` or `>= 1`). |
| `pkg/api/handlers_script_debug.go` | `requireExecutionLeader` | `session` | Interactive script debug/concurrency preflight allowed on held slot (`0` or `>= 1`). |
| `pkg/api/handlers_system_restart.go` | `requirePrimaryExecutionLeader` | `primary` | System controller/generator restart on slot 0. |
| `pkg/api/handlers_test_group_settings.go` | `isExecutionLeader`, `requireExecutionLeader` | `slot` | Per-test group settings mutations on owning slot. |
| `pkg/api/handlers_test_notes.go` | `executionLeaseName`, `requireExecutionLeader` | `slot` | Test note mutations fenced to active-window slot or slot 0 post-window (`WP3.3`). |
| `pkg/api/handlers_timeslots.go` | `requirePrimaryExecutionLeader` | `primary` | Reserved timeslot CRUD on slot 0. |
| `pkg/api/import_draft_attestation.go` | `isPrimaryExecutionLeader` | `primary` | Internal import-draft attestation attach/discard RPCs replicated to Primary slot 0 when no shared KeyWrapper is configured. |
| `pkg/api/interrupted_run_identity.go` | `executionLeaseName` | `slot` | Recording a run's archive source processes (LC-15) is fenced by the owning slot's execution lease under a durable execution fence. |
| `pkg/api/interrupted_run_resolution.go` | `isExecutionLeader` | `slot` | Interrupted run resolution gated by slot ownership. A worker slot's lease holder still in recovery takes the attestation only for runs its unverified-names recovery held (scale-out on, slot ≥ 1). |
| `pkg/api/interval_row_retention.go` | `isPrimaryExecutionLeader` | `primary` | Global interval metric row retention on slot 0. |
| `pkg/api/leased_job_runner.go` | `executionLeaseName`, `isExecutionLeader`, `isPrimaryExecutionLeader` | `primary` | RCA v2 & Eval async job runners on slot 0. |
| `pkg/api/live_tables_runtime.go` | `executionLeaseName` | `slot` | Per-run live table flush fenced by owning slot. |
| `pkg/api/monitor_json.go` | `isExecutionLeader` | `slot` | JSON monitor runtime gated to owning slot. |
| `pkg/api/monitor_retirement.go` | `executionLeaseName`, `isPrimaryExecutionLeader` | `primary` | Retired monitor cleanup on slot 0. |
| `pkg/api/object_ref_self_heal.go` | `executionLeaseName` | `session` | Object repository selector self-heal writeback fenced by owning slot. |
| `pkg/api/owner_routing.go` | `isExecutionLeader` | `infra` | 1-hop owner resolution and `isExecutionLeader` shortcut for held slots. |
| `pkg/api/persistence.go` | `executionLeaseName`, `holdsExecutionLeadership`, `isExecutionLeader` | `slot` | Test state reload, persistence, and stale-re-read scoped to own slot. |
| `pkg/api/pod_capacity.go` | `executionLeaseName` | `slot` | Pod capacity allocation fenced by owning slot. |
| `pkg/api/pod_capacity_adoption.go` | `executionLeaseName` | `slot` | Pod capacity adoption fenced by owning slot. |
| `pkg/api/pod_capacity_resize.go` | `executionLeaseName` | `slot` | Pod capacity resize fenced by owning slot. |
| `pkg/api/pod_capacity_standby_evacuation.go` | `executionLeaseName` | `slot` | Standby evacuation pod rebalance fenced by owning slot. |
| `pkg/api/preparation.go` | `isPrimaryExecutionLeader`, `requireExecutionLeader` | `primary` | Prepared starts require slot `0` (`A4`/`Q4`). |
| `pkg/api/prometheus_connections_inspections.go` | `isPrimaryExecutionLeader` | `primary` | Prometheus connection inspection on slot 0. |
| `pkg/api/provider_monitor_data.go` | `executionLeaseName` | `slot` | Per-run provider monitor persistence fenced by owning slot. |
| `pkg/api/provider_monitor_scheduler.go` | `isExecutionLeader`, `isPrimaryExecutionLeader` | `slot-local` / `primary` | Per-slot direct run-monitor polling per admitted slot leader; global provider inspection recovery and AppDynamics retirement on primary slot 0. |
| `pkg/api/rca_auto_admission.go` | `isPrimaryExecutionLeader` | `primary` | Automatic RCA job admission on slot 0. |
| `pkg/api/rca_provisional.go` | `isExecutionLeader` | `slot` | Provisional in-run root-cause readings of an ended run are served only by the controller that holds the run's execution slot (`isExecutionLeader` plus `runnerExecutionSlot() == test.executionSlot`). |
| `pkg/api/recordbridge_conversion.go` | `requireExecutionLeader` | `session` | Recorder conversion port gated by active slot leadership. |
| `pkg/api/refkeys.go` | `holdsExecutionLeadership` | `primary` / `slot` | `backfillTestRefKeys` requires `holdsExecutionLeadership()` and checks `ownsExecutionSlot(0)` when scale-out is enabled (`WP3.1`). |
| `pkg/api/replay_artifact_cleanup.go` | `isPrimaryExecutionLeader` | `primary` | Global replay artifact storage sweep on slot 0. |
| `pkg/api/report_auto_outputs.go` | `isExecutionLeader` | `primary` | Run-end report template output queue drained only by the execution leader at slot 0 (`isExecutionLeader` plus `runnerExecutionSlot() == 0`); leadership is re-checked before each claim and stale-claim ending, so a controller that loses the lease stops. |
| `pkg/api/run_adoption_intent.go` | `executionLeaseName` | `slot` | Run adoption intent records fenced by owning slot. |
| `pkg/api/run_archive_collection.go` | `executionLeaseName` | `slot` | Run archive collection state fenced by owning slot. |
| `pkg/api/run_archive_failure.go` | `executionLeaseName` | `slot` | Run archive failure metadata fenced by owning slot. |
| `pkg/api/run_continuity.go` | `executionLeaseName` | `slot` | Run continuity state fenced by owning slot. |
| `pkg/api/run_dataset_import.go` | `requirePrimaryExecutionLeader` | `primary` | Dataset import on slot 0. |
| `pkg/api/run_evacuation_checkpoint.go` | `executionLeaseName` | `slot` | Evacuation checkpoint fenced by owning slot. |
| `pkg/api/run_evacuation_rollback.go` | `executionLeaseName` | `slot` | Evacuation rollback fenced by owning slot. |
| `pkg/api/run_evacuation_rollforward.go` | `executionLeaseName` | `slot` | Evacuation rollforward fenced by owning slot. |
| `pkg/api/runner.go` | `executionLeaseName`, `holdsExecutionLeadership`, `isExecutionLeader`, `isPrimaryExecutionLeader` | `infra` | `TestRunner` leadership and slot helper predicates. |
| `pkg/api/runtime_adjustment.go` | `isExecutionLeader` | `slot` | Live runtime adjustment gated by owning slot. |
| `pkg/api/runtime_secret_attempt_recovery.go` | `holdsExecutionLeadership` | `slot` | Runtime secret attempt recovery scoped by slot. |
| `pkg/api/runtime_secret_retirement.go` | `holdsExecutionLeadership` | `slot` | Runtime secret retirement scoped by slot. |
| `pkg/api/schedule_occurrence_resolution.go` | `executionLeaseName` | `primary` | Global schedule occurrence resolution on slot 0. |
| `pkg/api/scheduler.go` | `executionLeaseName`, `isPrimaryExecutionLeader` | `primary` | Scenario scheduler & due schedule triggers on slot 0. |
| `pkg/api/scheduling_service.go` | `isExecutionLeader` | `infra` | Scheduling health leader flag report. |
| `pkg/api/server.go` | `holdsExecutionLeadership`, `isExecutionLeader`, `isPrimaryExecutionLeader` | `infra` | Admit/loss hooks, per-slot target refresh, and Primary slot-0 periodic tasks & inventory refresh (`isPrimaryExecutionLeader`). |
| `pkg/api/stop_at_termination.go` | `executionLeaseName`, `isExecutionLeader` | `slot` | The slot that owns the run fences stop-at continuity checkpoint updates with its execution lease. |
| `pkg/api/telemetry_checkpoint.go` | `executionLeaseName`, `holdsExecutionLeadership` | `slot` | Per-run telemetry checkpoint fenced by owning slot. |
| `pkg/api/telemetry_client_render.go` | `requireExecutionLeader` | `slot` | Browser client render telemetry ingestion on owning run's slot. |
| `pkg/api/telemetry_notification_runtime.go` | `isPrimaryExecutionLeader` | `primary` | Telemetry webhook notification worker on slot 0. |
| `pkg/api/telemetry_policy_segments.go` | `executionLeaseName` | `slot` | Telemetry policy segment persistence fenced by owning slot. |
| `pkg/api/telemetry_policy_segments_handlers.go` | `requireExecutionLeader` | `slot` | Telemetry policy segment mutation handler on owning slot. |
| `pkg/api/terminal_retry.go` | `holdsExecutionLeadership` | `slot` | Slot-scoped background terminal and pre-run failure retry admissibility (`executionSlotRetryAdmissibleLockFree`). |
| `pkg/api/test_notes.go` | `isExecutionLeader` | `slot` | Test notes annotation worker gated by leadership. |
| `pkg/api/testcreation.go` | `holdsExecutionLeadership`, `isExecutionLeader` | `primary` / `slot` | Test creation & CI materialization on slot 0. |
| `pkg/api/testexecution.go` | `ExecutionLeaseName`, `executionLeaseName`, `holdsExecutionLeadership`, `isExecutionLeader` | `slot` | Test start, queue promotion, ramp, reconciliation under owning slot. |
| `pkg/api/tests.go` | `executionLeaseName`, `isExecutionLeader` | `slot` | Run summary / stop / move guards scoped to owning slot (`executionLeaseName` + `isExecutionLeader`). |
| `pkg/api/timeslot_reservation.go` | `executionLeaseName`, `isExecutionLeader` | `primary` / `slot` | Timeslot acquisition & release on slot 0 (`WP3.3` specifies slot binding write). |
| `pkg/api/traffic_profile_runtime.go` | `isExecutionLeader` | `slot` | Runtime traffic profile updates gated to owning slot. |
| `pkg/storage/deployment_lease.go` | `executionLeaseName` | `infra` | Slot-matching parameter for fenced storage mutations. |
| `pkg/storage/live_tables.go` | `ExecutionLeaseName` | `slot` | Live table `ClaimLiveTable` dead-worker slot-0 adoption & revived-worker reclaim. |
| `pkg/storage/preparations.go` | `ExecutionLeaseName` | `primary` | Preparations explicitly fence on slot `0` (`execution_slot = 0` check + update). |
| `pkg/storage/scaleout_slot0_ledger_backfill.go` | `ExecutionLeaseName` | `primary` | Slot-0 quota ledger backfill (`BackfillSlotZeroQuotaReservationsIfLeaseHeld`) runs in one transaction fenced by the Primary slot-0 lease term (`ExecutionLeaseName`): a primary acquiring slot 0 with scale-out on writes the missing `test_quota_reservations` rows of load-generating slot-0 runs before it admits work. |
| `pkg/storage/scheduler_lease_state.go` | `ExecutionLeaseName` | `infra` | Read-only listing of live execution-slot lease generations (`LiveExecutionLeaseGenerationsContext`) used by generator ownership checks (SO-55). |
| `pkg/storage/sqlite.go` | `ExecutionLeaseName` | `infra` | Canonical constant definition and reserved `leaseDB` routing. |
| `pkg/storage/sqlite_cloud_connections.go` | `ExecutionLeaseName` | `primary` | Primary slot-0 fenced cloud connection create/update/health/delete (`CreateCloudConnectionIfLeaseHeld`, `UpdateCloudConnectionIfUnchangedIfLeaseHeld`, `UpdateCloudConnectionHealthIfLeaseHeld`, `DeleteCloudConnectionIfUnreferencedIfLeaseHeld`). |
| `pkg/storage/sqlite_cluster_connections.go` | `ExecutionLeaseName` | `primary` | Primary slot-0 fenced cluster connection create/update/health/delete (`DeleteClusterConnectionIfLeaseHeld` checks worker-slot child targets, `reverse_generator_owners`, pools, domains, and capacity refs). |
| `pkg/storage/sqlite_domain_deployment_targets.go` | `ExecutionLeaseName` | `primary` | Primary slot-0 fenced domain deployment target upsert/delete (`UpsertDomainDeploymentTargetIfUnchangedIfLeaseHeld`, `DeleteDomainDeploymentTargetIfLeaseHeld`). |
| `pkg/storage/sqlite_execution_lease_rotation.go` | `ExecutionLeaseName` | `infra` | Locks the target slot lease (`Rank 1`) and the shared slot guard (never slot 0's row, SO-09), refuses unaccepted grants before rotation; reads the cluster max generation. |
| `pkg/storage/sqlite_execution_targets.go` | `ExecutionLeaseName` | `primary` / `slot` | Execution target create/update locks source and target worker slot leases (ascending on Rank 1) -> Rank 2 Primary lease -> Rank 4b target row, rejects active slots on move, and advances inactive slot generation past cluster max; health/delete fence on Primary lease before Rank 4b mutation and check `reverse_generator_owners` plus capacity references. |
| `pkg/storage/sqlite_fleet.go` | `ExecutionLeaseName` | `slot` | Primary slot-0 fenced pool save/update/delete (`SaveFleetPoolIfLeaseHeld`, `UpdateFleetPoolIfUnchangedIfLeaseHeld`, `DeleteFleetPoolIfLeaseHeld`), capacity commit, cross-slot static disjointness, and idle pool rebind (`Rank 1 -> 2 -> 4 -> 7`). |
| `pkg/storage/sqlite_schedules.go` | `ExecutionLeaseName` | `infra` | `ExecutionLeaseNameForSlot` / `ExecutionSlotForLeaseName` canonical mapping. |
| `pkg/storage/sqlite_test_quota_reservations.go` | `ExecutionLeaseName` | `primary` | Primary slot-0 fenced run quota ledger (`test_quota_reservations`) transactions. |
| `pkg/storage/sqlite_tests.go` | `ExecutionLeaseName` | `primary` / `slot` | Fenced test placement, baseline, move, delete, and status transitions by lease slot. |
| `pkg/storage/storage.go` | `ExecutionLeaseName` | `infra` | Transition option field definitions. |
| `pkg/storage/test_pending_transition.go` | `ExecutionLeaseName` | `infra` | Pending transition checks parameter `ExecutionLeaseName` matches row's slot. |
| `pkg/storage/test_shakeout_transition.go` | `ExecutionLeaseName` | `infra` | Shakeout transition checks parameter `ExecutionLeaseName` matches row's slot. |
| `pkg/api/distributed_epoch.go` | `holdsExecutionLeadership` | `slot-local` | Epoch keeper maintains generator epoch claims for whichever slot holds leadership once targets are bound. |
| `pkg/api/generator_scale_limits.go` | `isExecutionLeader` | `slot-local` | Resolves Kubernetes StatefulSet scaling limits for the active controller's slot (`apexload-generator` vs `apexload-generator-slot-<N>`). |
| `pkg/api/scaleout_commands.go` | `holdsExecutionLeadership`, `isExecutionLeader`, `isPrimaryExecutionLeader` | `primary-only` / `slot-local` | Primary handles `reserve-run-quota`, `release-run-quota`, and `promotion-wake` (`isPrimaryExecutionLeader`); worker/slot execution handles `execute-start-grant` and `stop-test` (`isExecutionLeader`, `holdsExecutionLeadership`). |
| `pkg/api/scaleout_generator_targets.go` | `holdsExecutionLeadership`, `requireExecutionLeader` | `slot-local` | Validates and binds per-slot generator targets (`holdsExecutionLeadership`), and handles slot-owned generator routes (`requireExecutionLeader`). |
| `pkg/api/scaleout_grant_execution.go` | `holdsExecutionLeadership`, `isExecutionLeader`, `isPrimaryExecutionLeader` | `slot-local` / `primary-only` | Primary issues and sweeps remote start grants and voiding (`isPrimaryExecutionLeader`); active slots pick up and execute grants for their own slot (`isExecutionLeader`, `holdsExecutionLeadership`). |
| `pkg/api/scaleout_placement.go` | `isPrimaryExecutionLeader` | `primary-only` | Primary selects candidate accepting slots and evaluates placement constraints when admitting or queueing tests. |
| `pkg/api/scaleout_autoscaler.go` | `ExecutionLeaseName`, `holdsExecutionLeadership`, `isExecutionLeader`, `isPrimaryExecutionLeader`, `requireScaleOutPrimaryLeader` | `primary-only` / `slot-local` | Primary evaluates scale-out/in and Q2 standby retirement (`isPrimaryExecutionLeader`), handles manual drain/resume HTTP routes (`requireScaleOutPrimaryLeader`), and tracks per-slot heartbeats (`isExecutionLeader`, `holdsExecutionLeadership`). |
| `pkg/storage/scaleout_scale_state.go` | `ExecutionLeaseName` | `primary` | Primary slot-0 fenced controller scale state, worker slot emptiness, and standby retirement queries. |

> Notes:
> - `pkg/api/fleet_autoscaling.go` uses `leadership.IsAdmitted` and `runnerExecutionSlot` (not the 8 AST symbols above) for slot-local autoscaling exposition, so a standby emits no fleet autoscaling metrics while an admitted slot holder emits its own `<fleet>` or `<fleet>-slot-<N>` series.
> - `pkg/api/openapi_contract_infer.go` (`infra`: inspects guard call names as string literals for OpenAPI status inference) and `pkg/api/start_generator_availability.go` (`infra`: doc-comment reference) mention these guard names outside Go AST calls.
