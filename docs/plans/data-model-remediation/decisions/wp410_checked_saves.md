# WP4.10: checked saves for reusable blocks and monitoring collectors

**What the spec asks for.** `SaveReusableBlock` and `SaveMonitoringCollector` overwrite a row with no version check. WP4.10 adds "if-unchanged" variants, like the ones object repositories and correlation rulesets have (`UpdateCorrelationRulesetIfUnchanged`, `ps/sqlite_correlation_rulesets.go:204`, which uses `updated_at` as its version).

**What is true at main bc46c8923**

- **Neither save can overwrite anything through the API.**
  - Each is called once, from a create handler that mints a fresh id: `pkg/api/handlers_reusable_blocks.go:67` (id `block-<uuid>`) and `pkg/api/handlers_monitoring_collectors.go:55-60` (id `collector-<uuid>`).
  - The upsert's `ON CONFLICT … DO UPDATE` branch is therefore reachable only from tests or a future caller.
  - Both saves already lock the project and refuse a cross-project id.
- **Reusable blocks have no update route.** The only routes are GET, POST and DELETE (`pkg/api/route_catalog.go:352-354`). A block is replaced by deleting it and creating a new one.
- **Collectors are edited through a different path.**
  - PATCH uses `PatchMonitoringCollector` (`ps/sqlite_monitoring_collectors.go:186`). It is a per-field partial update scoped by id and project: last writer wins per field, and it returns 409 only when the row disappears.
  - Token rotation already has a check: `UpdateMonitoringCollectorTokenHashIfUnchanged` (`:259`) uses the old hash as its version.
- **Heartbeats rewrite `updated_at`.** Every collector heartbeat runs `UpdateMonitoringCollectorHealth` (`pkg/api/collector_metrics.go:191` → `ps/sqlite_monitoring_collectors.go:168`), which sets health, `last_seen_at` and `updated_at`. If `updated_at` were the version token, an admin's PATCH would return 409 whenever a heartbeat landed between their read and their save. For a live collector that is almost always.

**So the card as written is moot for blocks and would be harmful for collectors if it used `updated_at`.**

**Questions for you**

1. **Skip WP4.10?** Instead, make both saves create-only, so a duplicate id is refused rather than updated. That closes the latent overwrite with no new API.
2. **If you want lost-update protection on collector PATCH,** which token should it use?
   - **(a)** A new `revision` column that only admin edits bump. Heartbeats leave it alone. This needs a baseline edit before the seal.
   - **(b)** Compare the fields being changed (compare-and-set on the old values). No schema change.
   - **(c)** Stop heartbeats from touching `updated_at`, and use `updated_at`.

   PATCH clients (dashboard, API) would then have to send the token, and the OpenAPI document changes.
3. **Should a block update route be added?** That is product scope, not data-model work. Today none exists.

**Recommended default:** skip the if-unchanged variants. Instead:

- Turn both `Save*` upserts into create-only inserts that refuse a duplicate id, with a test each.
- Leave collector PATCH as a per-field last-writer-wins update, since every field it can change is owned by an admin.
- Record in the spec that WP4.10 closed as "no update path exists".

**Alternatives:**
- (2a) Add a collector `revision` column and an `expected_revision` on PATCH.
- (2b) Compare-and-set on the fields being changed, with no schema change.
- (2c) Move heartbeat freshness to `last_seen_at` only and use `updated_at` as the version token. This is the smallest change, but it changes what `updated_at` means in the UI.
- Implement the card literally, using `updated_at`. Not recommended, because of the heartbeat 409s.
