# WP4.5: which references get a foreign key (for owner review before any DDL)

**What this is.** WP4.5 adds database-enforced references. Its first deliverable is this classification, which you review before any schema change. The full per-column list is in `wp45_classification_table.md`, 125 rows checked at main bc46c8923.

**Proposed split**

- **Cascade (50).**
  - 35 `project_id` columns on tables that project delete already hard-deletes.
  - Run-owned rows: `live_tables`, `powerbi_publishes`, and live-table journal and finalizations.
  - Pure children: dashboard revisions, provisioning events, pool members, script recordings and links.
  - Denormalised schedule copies.
  - `scenario_drafts`.
  - Entra Graph refreshes.
- **Set null (12).** Optional pointers: timeslots, approvals, last-run pointers, the generator pool pointer, and the run/reservation pair.
- **No action (4).** Release and application pointers. Release and application deletes already refuse while anything references them, so a key matches today's behaviour.
- **Leave (55), with a reason on each row.**
  - Retained tables: audit, cleanup jobs, analysis, capacity intents, receipts.
  - History that outlives its parent: inspections, monitor polls and jobs, plan runs.
  - `''`-sentinel columns: `fleet_pools`, collector ids.
  - Reconciled live-table pointers.
- **Stop condition (4).** `github_check_links` and `github_check_intents`. They are reported, not constrained.

**Constraints that would break a current write or delete**

1. **Writers store `''` for an empty pointer.** About 15 pointer columns do this, including `scenario_schedules.timeslot_id` and `pending_approval_id`, `execution_plans.timeslot_id`, `application_id` and `release_id`, and the occurrence `run_id` and `approval_id`. A key rejects `''`, so each writer must bind NULL first.
2. **Project ids that can be NULL or `''`.** Fourteen nullable `project_id` tables fall outside WP4.1's list and need the same NOT NULL treatment. On two tables `''` means something:
   - `usage_accounting_snapshots`: `''` is a global snapshot.
   - `provisioning_requests`: binds the project id raw, and fleet work can have no project.
3. **Delete order.**
   - Project delete removes `project_live_tables` before `scenario_data_pool_bindings` (`ps/sqlite_projects.go:1675` vs `:1711`).
   - Schedule delete removes approvals before occurrences (`ps/sqlite_schedules.go:596-599`).
   - Dashboard delete removes the definition before its revisions (`ps/dashboard_definitions.go:408,417`).

   A no-action key would fail all three. The proposed cascade and set-null actions avoid that.
4. **Insert order.**
   - `project_live_tables` is inserted naming its first instance before that instance exists (`ps/project_live_table_sql.go:163-167`).
   - Pool members can be declared before their generator registers.

   Both are left unconstrained.
5. **Missing indexes.** Twenty proposed keys have no leading index; most are schedule and plan pointers.

**Questions for you**

- **Q1.** Accept the split as a whole?
- **Q2.** Timeslot pointers on schedules and plans. The spec says set null, but NULL means "no booking needed", so deleting a reservation would let the schedule launch unbooked. Set null, no action, or leave?
- **Q3.** `capacity_reservations.scenario_id`. Leave it, or use no action, so that scenario delete refuses while a booking names the scenario?
- **Q4.** `execution_plan_runs.plan_id`. Leave it (plan delete keeps run history), or cascade?
- **Q5.** `github_connections.user_id`. Leave it, or cascade so the stored token goes with the user?
- **Q6.** `scenario_drafts.scenario_id`. Cascade deletes unsaved drafts when their scenario is deleted. OK?
- **Q7.** Extend WP4.1's NOT NULL rule to the 14 nullable `project_id` tables, with NULL (not `''`) for the global usage snapshots and project-less provisioning requests?

**Recommended default:** approve the table as written, answering Q2 = set null (as the spec says), Q3 = leave, Q4 = leave, Q5 = leave, Q6 = cascade, Q7 = yes.

**Alternatives:**
- Constrain only the 50 cascades and the 4 no-action keys now, and defer the set-null pointers until their writers bind NULL.
- Narrow WP4.5 to pure children (about 15 keys) and keep the rest in the WP4.4 orphan audit.
