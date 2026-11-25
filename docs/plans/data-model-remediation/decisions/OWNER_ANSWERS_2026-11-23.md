# Owner answers, 2026-11-23

- WP4.5: classification approved as proposed (wp45_classification_table.md). scenario_drafts cascade with their scenario; the 14 other nullable project_id tables also become NOT NULL (NULL only for global usage snapshots and project-less provisioning requests); capacity_reservations.scenario_id, execution_plan_runs.plan_id and github_connections.user_id stay unconstrained.
- Timeslot pointers from schedules and plans to capacity_reservations: NO ACTION (a reservation cannot be deleted while referenced), not set null.
- WP4.10: SaveReusableBlock and SaveMonitoringCollector become create-only (refuse to overwrite); no version token.
- WP5.4: build per wp54_design.md (new singleton last in lock order; no FK on the log's test_id; 24 h horizon; 5 min reconcile; 5,000-entry fallback).
- WP5.5 and WP5.10: deferred until a real install provides measurements.
- WP5.4: USER chose keep counter design + fix stall + document ceiling (11/24).
- 2026-11-25 audit follow-up: owner chose "Fix all, reseal" (reopen the seal once for the audit's schema items; archive the latency probe series and prune only runs whose archive carries it; include the CI fixture-size env for the PostgreSQL plan test; commit this folder).
- 2026-11-25 accepted deviation (audit F4 / R8): the L7 lint allow-list grew from 2 to 4 entries. The two added entries are the PostgreSQL-only keyset indexes from WP5.8, which have no SQLite counterpart by design. PR #443 merged while that lint was red; #446 turned it green. The growth is justified and accepted; it is recorded here because it had no decision at the time.
