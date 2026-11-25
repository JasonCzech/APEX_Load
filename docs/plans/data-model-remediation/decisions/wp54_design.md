# WP5.4 run change log: design for review

**Problem.** Every follower refresh scans every run with `ListTests` (`pkg/api/persistence.go:827`), at most every 250 ms. The goal is to read only the runs that changed.

**Tables (baseline edit)**
- **`run_change_revision(id=1, revision, pruned_through)`.** A singleton, built like `scheduler_content_revision`.
- **`run_change_log(revision, test_id, op, changed_at)`.** Primary key `(revision, test_id)`, with an index on `changed_at`. `test_id` has no foreign key, because delete entries must outlive the run. That needs an R7 exception.

**Triggers on `tests`**
- **What fires:** insert, delete, and `UPDATE OF` the 57 columns followers read, only when a value changes.
- **What is excluded:** every column except `telemetry_checkpoint_json` and `telemetry_checkpoint_revision` is tracked. Those two are excluded.
- **The change test:** a `WHEN OLD.c IS NOT NEW.c` filter. The pattern already exists in `ps/script_content_revision_tracking.go:35`.
- **SQLite:** row triggers. With a single writer there are no gaps.
- **PostgreSQL:** a deferred constraint trigger, as in `ps/scheduler_content_version.go:89-119`. It takes one revision per transaction at commit, so revision order equals commit order.

**Writes skipped (verified at head)**
- **Not tracked:**
  - `SaveTelemetryCheckpoint` (`ps/telemetry_checkpoint.go:68`), which runs per accepted metrics batch;
  - the three checkpoint clears (`ps/sqlite_archive_finalization.go:673`, `ps/run_archive_failure.go:97,138`).
- **No-op updates, dropped by `WHEN`:**
  - `project_id = project_id` in `lockExistingTestPlacement` (`ps/sqlite_tests.go:516`), which runs on every SaveTest on both dialects;
  - `id = id` in `ps/telemetry_notification_outbox.go:105` and `ps/rca_auto_admission.go:35`;
  - `status = status` in `ps/test_shakeout_transition.go:102`;
  - full SaveTest upserts that change nothing.

**Reader**
1. Read the revision. If it is unchanged, stop: an idle refresh costs 1 statement.
2. Otherwise read the log past the cursor and fetch the changed runs by id, 500 per statement.
3. Apply each run through `applyStoredManagedTestSnapshot`. Delete entries evict the run directly.

A full reload remains for:
- a cursor behind `pruned_through`;
- more than 5,000 entries;
- leadership acquisition;
- a 5-minute reconcile.

At boot the follower reads the revision before the full scan, so it replays writes made during the scan.

**Pruning.** The leader deletes entries older than 24 hours in batches of 5,000 and advances `pruned_through`.

**Statement counts**
- Idle refresh: 1.
- k changed runs: 2 + ⌈k/500⌉, plus WP5.2 hydration for new runs.
- Write cost: checkpoint writes add 0. A tracked row write adds 2 on SQLite, and 1 plus 1 per transaction on PostgreSQL.

**Risks**
1. **PostgreSQL deadlock (40P01).** It can happen between this singleton and the scheduler and admission singletons that run-start transactions also take. The fix is a fixed lock order (`ps/start_admission_revision.go:153-178`).
2. **History, archives and notes are not logged.** That is unchanged from today's reuse path.
3. **Runs with traffic profiles log once per profile point,** because each point is a full SaveTest. The spacing between points was not verified.

**Questions for you**
- Accept the R7 exception?
- Accept the singleton-lock design?
- Accept the 24-hour horizon, the 5-minute reconcile and the 5,000-entry fallback?

**Recommended default:** build the design as above, with the new singleton last in the lock order and a PostgreSQL test that drives all three singletons concurrently.

**Alternatives:**
- A sequence plus a `pg_snapshot_xmin` horizon. No singleton lock, but the reader is harder.
- An `updated_at` column on `tests` with a keyset read. Simpler, but deletes are found only by the reconcile.
