# Enterprise Platform Runbook

Runbooks and reference procedures for enterprise data services, platform operations, architecture, and database migration.


## Enterprise Data Platform Operations Runbook

This runbook covers the production data platform split used by HA APEX Load deployments:

- PostgreSQL is the authoritative metadata store.
- Redis or Valkey is ephemeral live state, idempotency, rate-limit, and websocket fanout coordination.
- Object storage owns immutable run archive evidence.
- Prometheus-compatible remote-write owns long-term operational metrics.

SQLite, filesystem archives, and in-memory cache remain supported for local development and single-controller evaluations.

### Readiness Gate

Use `GET /api/v1/system/readiness` before adding a controller pod to service. The endpoint runs all ten probes concurrently under a shared response deadline:

| Check | Expected production state |
| --- | --- |
| `kubernetes_api` | `ready` when Kubernetes restart/pod-watch integration is disabled, or when enabled with valid namespace and pod-list RBAC (`degraded` on advisory RBAC or API timeout) |
| `metadata_store` | `ready`, `store_type=postgres`, migration version present, `lease_capability=true` |
| `archive_writer` | `ready`, object backend configured, local staging directory writable |
| `cache_backend` | `ready`, `cache_backend=redis`, Redis/Valkey URL configured, fanout channel visible (`degraded` while Redis/Valkey is unreachable; `not_ready` when the cache configuration is invalid or Redis/Valkey refuses the credentials or TLS settings of a controller that has not reached it since it started, including TLS against a server that does not speak TLS) |
| `generator_rpc` | `ready`, or `degraded` only when a subset of configured load generators is temporarily unreachable |
| `telemetry_fanout` | `ready`, WebSocket hub initialized and positive `metrics_interval_seconds` |
| `auth_mode` | `ready` (`trusted_headers` or `oidc` in production; `dev` bypass or `local` test login reports `degraded`) |
| `platform_integrations` | `ready`, reporting `grpc_transport`, `secret_resolver`, `object_archive`, `prometheus_scaling_source`, `azure_identity`, `aws_identity`, `wrapping_key` (`conflict=false`), and `dashboard_static_assets` (`status=ready`, `index_html=true`, `asset_count > 0`; missing static assets or conflicting KMS/Key Vault wrapping keys report `degraded`) |
| `github_enterprise` | `ready` when disabled or when enabled with configured authentication and token encryption (`not_ready` if enabled without auth or token encryption; `degraded` if Checks lack a GitHub App or a configured webhook secret env var is empty) |
| `scheduler_state` | `ready`, or `degraded` when enabled schedules carry previous execution errors |

A probe that has not finished by the response deadline reports `reason` `probe_timeout`. Without multi-controller scale-out each dependency call is limited to 2 seconds and an unfinished check fails as listed above. With `APEXLOAD_CONTROLLER_SCALE_OUT=true` a busy controller is not taken out of the Service for a slow dependency: each probe runs in the background and its dependency call (metadata store, Kubernetes API, cache) may take up to 12 seconds. Until a run finishes, the check answers with its last completed `ready` or `degraded` result, marked `cached_grace=true` with its age in `cached_age_ms`, for at most 15 seconds after that result; a run older than 7.5 seconds no longer holds back a fresh one. A probe that completes with a `degraded` result, or with a failure other than a timeout, answers with that result at once; one whose dependency call times out (`not_ready`, `probe_timeout`) answers like an unfinished probe, with the last completed result. A check whose last completed result is older than 15 seconds fails as usual.

A Redis/Valkey that cannot be reached or answers too slowly (`reason` `probe_failed`, `probe_timeout`, or `probe_canceled`) makes `cache_backend` `degraded`, and readiness still answers 200. The HA manifests use this route as the Kubernetes readiness probe, and the execution lease and every durable record are in PostgreSQL, so a Redis outage alone must not take every controller out of the Service at once. A PostgreSQL failure still makes `metadata_store` `not_ready` and readiness 503, with or without Redis. A broken cache setup is `not_ready`, so a bad rollout stops at its first replica: an invalid configuration (`reason` `configuration_invalid`), and, on a controller that has not reached Redis/Valkey since it started (no successful readiness probe or fan-out subscription yet), a refusal of its credentials (`authentication_failed`: a wrong password, `NOAUTH`, `NOPERM`) or of its TLS settings (`tls_failed`: an untrusted or mismatched certificate, a client certificate the server requires, or TLS enabled on the controller against a server that does not speak TLS). A refusal that starts after the controller had reached the cache (a key regenerated or a certificate expired on the Redis side, which every replica sees at once) reads as `degraded` with the same reason, so it does not take every controller out of the Service; fix the setting and restart the controllers. A wrong host or port, and a Redis/Valkey that requires TLS while the controller sends plain text, usually cannot be told from an outage and read as `degraded` (`probe_failed` or `probe_timeout`), so after a rollout check that `cache_backend` is `ready`, not only that readiness answers 200. A rollout done while Redis/Valkey is unreachable is not gated by the cache at all: its controllers go ready while the cache reads `degraded`, and if Redis/Valkey then refuses their settings when it returns, they all go `not_ready` together. Do not roll out while `cache_backend` is `degraded`, and confirm it is `ready` before finishing a rollout. What a controller loses while Redis is down is listed in [Redis Or Valkey Loss](#redis-or-valkey-loss).

### PostgreSQL Backup And Restore

Use managed PostgreSQL point-in-time recovery where possible. At minimum:

1. Enable continuous WAL archiving and daily logical dumps.
2. Retain backups longer than the longest audit and reporting retention policy.
3. Test restore into an isolated database before each major release.
4. Validate counts after restore for domains, repositories, categories, projects, releases, scripts, scenarios, tests, schedules, schedule occurrences, approvals, audit events, service accounts, usage snapshots, and archive metadata.

A controller started on a restored database deletes no old device files in its first hour when the backup is from before the last hourly check that could delete: the database and the archive root (with object storage, the controller's local staging directory) then hold different IDs for the first check. A newer backup, or an archive root restored from the same moment as the database, counts as an ordinary restart, and the deletion can begin after 5 minutes. To keep the files for longer than that, set `APEXLOAD_ARCHIVE_DEVICE_EVIDENCE_RETENTION_DAYS=off` before you start it. Back up and restore the archive root or bucket together with the database: a restored database can name archive copies that were replaced and removed since.

PostgreSQL is the only source of truth for scheduler leases and schedule occurrence reconciliation. Do not use Redis locks as a substitute for database leases.

### Object Archive Recovery

Run archives are immutable evidence. Configure bucket/container versioning and lifecycle rules outside APEX Load:

- Keep `manifest.json`, transaction CSV/JSONL, resource samples, summaries, reports, browser evidence, and Parquet artifacts under the same run prefix.
- Use the retention events in the audit log as the trail for prune and delete decisions: `archive.retention.prune` (Apply Retention, run archives), `archive.retention.har_prune` (HAR files) and `archive.retention.device_evidence_delete` (device videos, screenshots and device logs, which the controller deletes by itself; it gives the run, the number of files and bytes by kind, and the days in force).
- For accidental object deletion, restore the complete run prefix before serving archive downloads.
- If only local staging data is lost, APEX Load can materialize missing local files from object storage when archive metadata includes object URIs.

### Redis Or Valkey Loss

Redis/Valkey stores ephemeral state only. A cache restart may lose:

- active run snapshots used by dashboards,
- generator inventory cache entries,
- idempotency reservations,
- service-account rate-limit counters,
- websocket fanout messages in flight.

While Redis/Valkey is unreachable, every controller stays in service (`cache_backend` is `degraded`, readiness answers 200), the execution lease holds, and runs go on. What still depends on Redis/Valkey:

| Path | During the outage |
| --- | --- |
| Test stop and abort (`POST /api/v1/tests/{id}/stop`, `/abort`), CI abort (`POST /api/v1/ci/runs/{id}/abort`), linked remote run stop and abort, execution-plan run stop (`POST /api/v1/execution-plans/{id}/runs/{runId}/stop`) | Served, with or without an `Idempotency-Key`. They never reserve the key: a stop or abort is idempotent on its run, so a repeated one, during the outage or after it with the same key, answers 200 with the run's status instead of `409`. A repeated execution-plan run stop answers 200 while any of the plan run's tests is still ending, and `409` (`this plan run has already finished`) once all have ended. A service-account API key's rate limit is metered by each controller on its own for them while the store is down: each controller allows the full `APEXLOAD_API_KEY_RATE_LIMIT_PER_MINUTE`, so across a fleet of N controllers one key can send up to N times the limit until Redis/Valkey returns, when the shared count takes over again. |
| Other mutations sent with an `Idempotency-Key` | `503`. Send the request without the key, or retry after Redis/Valkey returns. Requests without a key, and the creates with their own stored idempotency (tests, CI runs, scripts, scenarios), are not affected. The dashboard's **Prepare** always sends a key (`POST /api/v1/tests/{id}/preparation`), so it is refused until Redis/Valkey returns. |
| Requests with a service-account API key while `APEXLOAD_API_KEY_RATE_LIMIT_PER_MINUTE` is set | `503` (`service account rate-limit store unavailable`), except the run stops above. |
| Reverse generator connections (`/api/v1/generator-gateway/connect`), OIDC sign-in, local sign-in | Served. Their rate limits are metered by each controller on its own until Redis/Valkey returns, so across the fleet a caller gets the limit once per controller. |
| GitHub Actions OIDC token exchange (`POST /api/v1/auth/ci/github/exchange`) | `503`. Its rate limit and its token-replay protection need the shared store, so no CI token is issued; CI tokens already issued keep working (their requests do not use Redis/Valkey), and a job retried after the outage succeeds. |
| Live updates in the dashboard | A WebSocket client sees only the events of the controller it is connected to: events from other controllers are not relayed, and those published during the outage are lost. A controller started while Redis/Valkey is down keeps retrying its fan-out subscription (capped exponential backoff with jitter, up to 30 s apart; the first failure is logged at WARN, later ones at most every 5 minutes) and relays again once it subscribes. A live subscription reconnects and resubscribes on its own. |
| Entra directory search, client error reports, support-request throttling | `503` while their rate limit store is down. |

Two readiness trade-offs follow from judging a cache refusal by whether this controller process has reached Redis/Valkey since it started (see [Readiness Gate](#readiness-gate)):

- A controller that starts while Redis/Valkey refuses its credentials or TLS settings reads `not_ready`, even when the refusal began on the Redis side after the fleet had been running (a regenerated password, a rotated or expired server certificate). The controllers already running read `degraded` and stay in the Service, but every one that restarts during the change (a crash, a node drain, a reschedule, a rollout) stays out of the Service until Redis/Valkey accepts its settings again, so the Service shrinks with each restart. Fix the Redis side, or update `APEXLOAD_REDIS_URL` / `APEXLOAD_REDIS_TLS` to match it, before restarting controllers; do not restart them to "clear" the refusal.
- A wrong Redis/Valkey host or port, or a server that requires TLS from a controller sending plain text, usually cannot be told from an outage, so it reads `degraded`, readiness answers 200, and a rollout carrying such a typo is not halted at its first replica. Every replica of that rollout then runs without the shared cache. After every rollout, confirm `cache_backend` is `ready`.

Expected recovery:

1. Controllers reconnect and readiness returns to `ready`.
2. Fresh live metrics repopulate active run snapshots.
3. Generator inventory cache repopulates on the next inventory/readiness pass.
4. Duplicate idempotency protection starts from an empty window after cache loss.
5. Durable run state, schedules, approvals, and archives remain intact in PostgreSQL/object storage.

For HA production, run Redis/Valkey as a managed service or use a replicated operator. The checked-in `deployments/k8s/ha/redis-valkey.example.yaml` is a reference baseline, not a complete managed-cache replacement.

### Metrics Retention

APEX Load exposes compact runtime metrics and writes typed summaries to SQL/archive evidence. Long-term high-cardinality operational analysis belongs in the Prometheus-compatible backend.

Recommended retention boundaries:

- Live dashboard: seconds to minutes, websocket/cache backed.
- SQL interval summaries: release comparison and report queries.
- Prometheus remote-write: fleet, controller, and generator operations over weeks/months.
- Object archives: immutable run evidence according to compliance class.

#### Interval-row retention

Each run stores up to 3,600 interval rows in `test_interval_summaries` (and,
for metrics the typed table cannot hold, `test_history`). Once a finished
run's archive is complete, the archive's interval file holds the same
intervals. Interval-row retention deletes the database copy of older runs.
It is off by default.

| Variable | Default | Meaning |
| --- | --- | --- |
| `APEXLOAD_INTERVAL_ROW_RETENTION_DAYS` | `0` (off) | Delete the interval rows of finished runs whose archive completed at least this many days ago. `0`, a negative value or a value that is not a whole number turns retention off. |
| `APEXLOAD_INTERVAL_ROW_RETENTION_INTERVAL` | `1h` | How often the pass runs. |
| `APEXLOAD_ARCHIVE_RETENTION_INCLUDE_PRUNED_HISTORY` | unset | Set to `1` to let archive retention delete the archives of runs whose interval rows were pruned. |

How it behaves:

- Only the execution leader runs the pass, and it stops when the controller
  loses the execution lease. Each pass handles at most 25 runs, oldest
  archive first.
- A run is pruned only when it is finished and its archive is complete. The
  run is skipped while its archive has a finalization job (pending or
  failing), a refresh job, a recorded archive failure, a replica hold, an
  unresolved collection intent or a cleanup job.
- Before a run is pruned, the controller opens its archive and checks it:
  - the manifest matches the checksum the catalog records;
  - the interval file holds exactly the number of intervals the manifest
    counts, and no fewer than the database holds;
  - every generator source was collected;
  - the interval-distribution sidecar is present, and so is the
    joint-interval sidecar when the run has a joint evidence projection.
    Both are copied from the database rows and cannot be rebuilt afterwards.

  A run that fails any check keeps its rows, and the reason is logged.
- The pass first records `tests.interval_rows_pruned_at`, then deletes the
  rows in chunks of 5,000, one statement each. A pass that stops part way is
  finished by a later pass; the delete that finds nothing left records
  `tests.interval_rows_deleted_at`, and no later pass reads that run again.
  Neither stamp is ever cleared.
- From the stamp on, run metrics, the history window, dependency evidence
  and byte series are read from the archive's interval and transaction files.
  A live-mode native evidence query is answered from the archive with a
  warning (see [Native Analytics](NATIVE_ANALYTICS.md)). The archive's
  interval rows hold no native evidence and no latency probe, so those fields
  are absent from a pruned run's history points.
- If a pruned run's archive cannot be read, those routes answer `503` with
  `interval history unavailable` and a `ref` to the logged detail. They never
  answer with an empty history.
- If a sidecar was never written for a pruned run, an adjunct refresh logs
  `interval rows of this run were removed by retention` and leaves it absent.
  The pass does not prune such runs.
- Archive retention keeps the archive of a pruned run, because it is the
  only copy of the run's interval history. The plan and apply responses list
  it under `kept` with the reason `kept: interval rows pruned`. Set
  `APEXLOAD_ARCHIVE_RETENTION_INCLUDE_PRUNED_HISTORY=1` to delete these
  archives with the rest; their interval history is then gone.
- With TimescaleDB, `test_interval_summaries` is a hypertable. Each chunk
  delete names one run and selects its oldest rows by `(test_id, timestamp)`,
  so it uses each hypertable chunk's index and never drops chunks.

### HA Controller Notes

Use at least two controller replicas with:

- shared PostgreSQL,
- shared Redis/Valkey,
- shared object archive backend,
- readiness probe on `/api/v1/system/readiness`,
- pod anti-affinity across nodes,
- durable scheduler leases in PostgreSQL.

The example HA deployment is in `deployments/k8s/ha/controller-ha-deployment.example.yaml`.

Script debugger sessions and their live WebSocket events stay on the controller
that started the session; their raw evidence is not sent through Redis/Valkey
fanout. Configure the ingress or load balancer to route both the debugger's API
requests and its WebSocket connection to that controller for the session's
lifetime. The example deployment does not configure this affinity. A controller
failure ends its local debugger sessions.

#### Starts while no load generator accepts the execution term

Generators accept work only for the leader's current execution term. If they
let that term lapse, the leader refuses new starts before any admission work
until a generator accepts its term again. This happens, for example, after a
network cut between the leader and its generators, or a database outage that
ends too late for the leader to renew its lease before the generators' term
runs out. (A leader whose renewal fails with an error retries every 2 seconds
instead of waiting for the next 10-second renewal, so a database outage that
refuses connections, spans two renewals and ends a few seconds before the
lease would expire usually leaves the term in place. A renewal attempt that
hangs instead, for example on a pooled connection left dead by a PostgreSQL
failover whose old address now drops packets, is given up after 5 seconds
(longer on a database link whose recent renewals were slow), its connection
is closed, and the retry 2 seconds later gets the rest of the lease (13
seconds). The retry runs on the lease pool's other connection if one is open
and it answers a check within the connection bound below (5 seconds); one
that does not answer, because the failover left it dead too, is closed at
that bound and the retry opens a new connection. So a database that answers
new connections keeps the lease. A database that suddenly becomes slow keeps
it too when the retry can run on the pool's other connection and one renewal
takes less than about 13 seconds; that connection is open only while lease
calls have recently overlapped, though, so usually the retry has to open a
new connection, and then it keeps the lease only if the connection opens
within its bound and the renewal still fits in what is left (see below).
Once a slow renewal has completed, later renewals are given at least four
times as long (all the time their lease has left, on a link slower than about
4 seconds). Two hung attempts in a row lose the lease, since the retry is the
last attempt; a second dead pooled connection does not cause that, because
the check gives it up within the bound. Opening a connection for a renewal is bounded on its
own: the host name lookup, which is made afresh for every connection, by 5
seconds (or four times the slowest recent completed renewal on a slow link;
a renewal that was given up does not raise it in practice, since it ran only
as long as its own bound), and the connection to each address it finds by the
same again. A leader whose pool holds only one lease connection (the usual
case) therefore loses the lease after one renewal is given up if the database
then takes longer than that bound to open a new connection, or refuses one
because it is at `max_connections`: this is a known limit. So
a retry whose new connection hangs after a failover, because a DNS answer
still names the old address (cluster DNS such as CoreDNS can cache it for up
to 30 seconds) or a virtual IP or Service endpoint has not moved yet, fails
after 5 seconds instead of holding the rest of the lease, and the renewal is
tried again on another new connection while the lease lasts (with the
defaults and a database host name with one address, after a renewal 10
seconds into a 30-second lease hangs, new connections are tried at about 17,
22 and 29 seconds). A database that answers new connections at the new address
within that time keeps the lease; keep the DNS TTL of the database host name
short. The bound applies to each address a new connection tries: with a
database URL that lists several hosts (`host=a,b` with
`target_session_attrs=read-write`) or a host name that resolves to several
addresses, an address that drops the connection attempt is given up after
the bound and the next one is tried in the same connection attempt, so a
standby promoted to primary is reached even while the old primary's address
black-holes traffic (each address tried adds up to 5 seconds when every one
hangs). Every new connection tries the addresses in order, though, so while
the first one black-holes, each reaches the next only 5 seconds in, and the
times above no longer hold: with the defaults and two addresses of which the
first hangs, the second is first tried about 22 seconds into the lease, again
at about 27 seconds only if that try failed at once, and not by the retry at
29 seconds, whose last second goes to the first address: about one try at
the new primary per lease. A `connect_timeout` in the database URL longer than the bound is
lowered to it for the lease connections; a shorter one is kept. A database
that suddenly becomes so slow that opening a connection takes more than 5
seconds loses the lease after a renewal is given up unless the retry can run
on the pool's other connection; so do a database at `max_connections`, which
refuses every new connection, and a renewal whose new
connection's host name lookup needs the DNS client's second try (5 seconds
each), for example after a dropped DNS packet with Kubernetes' `ndots:5`
search list; the next renewal tries again. A controller that does not lead
gives the lookup and each address of a lease connection 15 seconds instead,
which leaves room for that second try, lowered for the addresses when they
would not otherwise all fit, with one to spare, within its 30-second
acquisition call (10 seconds each for two addresses), and the controller's
startup check of the lease
connections 30 seconds. Lease connections opened outside a renewal or
acquisition (a release, the holder check, a connection the pool opens in the
background) use the bound of the controller's last renewal or acquisition. The attempt that cannot be followed by another before the last 3
seconds of the lease waits for the rest of it, so a renewal queued behind the
lease row's lock still lands; the time a renewal waited for that lock is not
counted as link latency. A renewal given up can still reach the database
later, after the link heals: the driver sends a cancel request when it gives
up, but that cannot stop statement bytes already on their way. If the leader
had already lost the lease, such a late renewal keeps the lease row under
the old leader's ended term for up to one TTL (30 seconds by default), even
after the old leader released it, and other controllers wait that long to
take over. The old leader does not lead under it and refuses that term's
token itself, so no fenced write of the ended term goes through, and the late
renewal never takes a lease row that names another controller. If the
database answers no renewal before the leader's local lease deadline, the
leader loses the lease rather than rotating its term: it stops
its fail-policy and local runs, leaves armed continue-policy runs to their
generators, and the next acquisition, by any controller, is one generation
higher. See [HA Controller Behavior](#ha-controller-behavior).) A leader that kept
its lease rebinds the generators' term itself, usually within a few seconds.

A run held as interrupted (`STOPPING` while it waits for its generators to
confirm the stop, or for the attestation at
`POST /api/v1/tests/{id}/interrupted-stop/resolve`), and a run whose hold is
still being written, do not keep the leader from rebinding the term: the
leader has no load of theirs to command. They stay held under the new term.
The new term's settle loop proves the stop under the new generation, and a
continue-policy run held this way is taken over again as a stopping run and
ends with the outcome already recorded for it. The attestation works under the
new term as before. Only a run with load the leader still commands on a
generator that did not lapse makes the leader wait, as it always has.

#### Generators that return at a new address

A held run's generators can come back at new pod IP addresses: after a zone or
node outage the kubelet recreates their pod sandboxes. The settle loop then
proves the stop through the same generator at its new address when all of
these hold:

- the run recorded the generator's process at dispatch (its generator ID,
  process incarnation and pod UID, from the epoch claim; runs started before
  this change recorded none);
- the inventory lists exactly one Ready pod with that pod UID, at an address
  other than the recorded one;
- the generator there reports the same generator ID and pod UID, and is
  either the same process or a restart of it that restored the execution
  generation the run was dispatched under; and
- it accepts this term's epoch claim (for a run held by a failed adoption,
  its replayed adoption finds no unfinished trace of the run).

A pod UID belongs to one pod object; a forced deletion or a recreated pod has
a new UID and still needs proof at the recorded address or the attestation, as
do runs without a recorded process, generators that predate the identity
fields, and fleets outside Kubernetes. The generator learns its pod UID from
`APEXLOAD_POD_UID` (the downward API, `metadata.uid`), which every shipped
generator manifest sets.

While a run is held, its reason names each generator still unconfirmed, as
`awaiting stop proof from generators: <generator> (zone <zone>, <address>)`;
an attested run's final reason lists them as `unconfirmed generators: …`, and
a run proven automatically notes any generator confirmed at a new address.
The zone is the generator node's `topology.kubernetes.io/zone` label, which
needs the opt-in node-read ClusterRole (`node-read.optional.yaml` in the AKS
and EKS overlays); without it the zone reads `unknown`.

Until the term is rebound, a start answers `503` with code `load_generators_unavailable`
and `Retry-After: 5`. The test is unchanged and can be started again; it is not
recorded as failed.

Start paths and what each does with that answer:

- A start through the API or CLI (`POST /api/v1/tests/{id}/start`) returns
  the 503 to the caller, who retries after `Retry-After`.
- A scheduled start is retried by the controller. The occurrence stays
  `queued` with reason `start_retrying` until a generator accepts the term.
- A CI run start returns the 503 to the CI caller and is also retried in the
  background by the queued-CI recovery.
- An execution plan entry keeps its test `QUEUED` and is started later. A
  sequential plan's entry stays `running`. A parallel plan's entry shows
  "waiting to be admitted" until it starts. While a sequential entry waits,
  the leader re-checks its plan runs with backoff. Those checks leave alone a
  parallel plan the leader is creating at that moment, so a plan started
  during the outage is created normally. Only a parallel plan run that an
  earlier leader term or a stopped controller left unfinished is closed by
  recovery.
- Preparing a run (`POST /api/v1/tests/{id}/preparation`) returns the 503, as
  it does `start_admission_temporarily_unavailable` (`Retry-After: 1`) for a
  start refused because admission state changed. A
  preparation the refusal left behind is discarded, so a retry with the same
  `Idempotency-Key` creates a fresh one. That also holds after a term change,
  because the old term's preparation is discarded on the retry. Only a discard
  that fails while the term is current (for example on a database error)
  leaves the preparation marked `failed`, and the retry then needs a new
  `Idempotency-Key`.
- Starting a ready preparation whose run had to give way to the term rotation
  answers `409` with code `preparation_aborted_term_rotation` and no
  `Retry-After`. That preparation has failed; create a new one.

#### PostgreSQL role privileges for lease takeover

A controller that froze or lost its network while inside a fenced write can
keep the execution lease's row locked after its lease expired, which would
block the successor. The successor therefore ends that controller's database
session when it takes over:

- Each fenced transaction marks its session, for the rest of the transaction
  only, with an `application_name` of the form
  `apexload-fence/<lease>/<owner>/<deadline>`. `<lease>` identifies this
  installation's lease table and lease, so installations that share a
  database in different schemas never match each other.
- The mark carries the transaction's deadline, so its value changes with every
  fenced transaction, and the session's own name (default
  `apexload-controller`) returns when the transaction ends. Tools that group or
  filter by `application_name` therefore see one distinct value per fenced
  transaction. Examples are RDS Performance Insights, Datadog Database
  Monitoring's `app` tag, and `log_line_prefix` with `%a`. Filters that select
  controller sessions should also match the `apexload-fence/` prefix.
  `application_name` is the only `pg_stat_activity` column every role can
  read, which is why the mark lives there, and a mark that also kept the
  session's own name would not fit its 63 bytes.
- The deadline is the controller's own local lease deadline when its store
  knows it; past that, the controller refuses to commit, so nothing it could
  still commit is lost. Otherwise the deadline is the lease's expiry. In that
  case a write that was slow but still alive is rolled back, and the
  controller sees a failed write, as for any lost database session.
- A takeover that cannot lock the lease row within one second calls
  `pg_terminate_backend` on sessions so marked. It does so only when all of
  these hold: the mark names the same lease and another owner, the mark's
  deadline has passed by the database clock, and the lease row is expired.
- Renewals, other acquisitions and every other session carry no mark and are
  never ended. A takeover that ends nothing keeps waiting for the lock, as
  before.

Required privileges:

- Finding the session needs none: `application_name` is visible in
  `pg_stat_activity` to every role.
- Ending it needs either that every controller replica connects as the same
  database role (the default), or `GRANT pg_signal_backend TO <role>` for each
  controller role when replicas use different roles. `pg_signal_backend` cannot
  end superuser sessions, so the controllers must not connect as a superuser.
- Without the privilege, the controller logs once
  (`cannot terminate an expired scheduler lease holder ...`, naming the grant)
  and waits for the frozen session to end on its own. The fenced transaction's
  idle limit ends it on the server: the time left until its deadline plus half
  a second, counted from its last statement. That is up to about as long
  again as the time the frozen controller had left. On PostgreSQL 17 and
  later, `transaction_timeout` ends a fenced transaction with a known local
  deadline at that deadline.

## Enterprise Platform Architecture Runbook

This runbook defines the production reference architecture for APEX Load as a shared enterprise performance testing platform.

### Reference Architecture

| Component | Primary responsibility | Durable state ownership |
| --- | --- | --- |
| Controller API | REST API, WebSocket streams, Auth/RBAC, scheduling, orchestration, capacity advice, archive/report APIs | Metadata records, run state, settings, audit events |
| Scenario scheduler | Materializes due scenario schedules into queued runs | Schedule records and materialized run records |
| Load generators | Execute protocol load, stream metrics, produce per-run artifacts | Durable execution-generation high-water and retained run artifacts; no metadata intent ownership |
| Dashboard | Static React SPA served by the controller | No server-side state |
| Metadata store | Projects, applications, releases, scripts, scenarios, schedules, settings, service accounts, tests, audit events | System of record |
| Archive store | Immutable run bundles, manifests, JSONL/Parquet exports, reports, browser diagnostics | Evidence and reporting artifacts |
| Telemetry pipeline | Hot-path live metrics, Prometheus scrape output, WebSocket fan-out | Transient live state and downstream metrics |

Generators are replaceable workers. The controller and metadata store own intent, governance, scheduling decisions, and run history. Archive artifacts are immutable evidence once a run completes.

### State Ownership

| State family | Owner | Scope | Restart contract |
| --- | --- | --- | --- |
| System settings | Controller API and metadata store | Global | Reload from metadata on startup |
| Projects and folders | Controller API and metadata store | Project | Persisted and audit-scoped |
| Applications and releases | Controller API and metadata store | Project/application | Persisted; releases can be archived when no associated results block removal |
| Scripts | Controller API and metadata store | Project/folder | Persisted JSON DSL plus import metadata |
| Scenarios and schedules | Controller API, scheduler, metadata store | Project/scenario | Schedules reload and resume next due evaluation |
| Test runs | Controller API and metadata store | Project/release/scenario | Queued and terminal runs reload; pending work is reconciled |
| Generator inventory | Distributed execution backend | Controller runtime | Re-probed; not durable control-plane state |
| Live metrics | Controller runtime and WebSocket hub | Test run | Best-effort transient stream; archived summaries provide post-run evidence |
| Run archives | Archive writer/store | Test run | Immutable once finalized; metadata points to manifest path |
| Audit events | Controller API and metadata store | Global/project | Persisted with actor, action, target, and outcome |

### Single Controller: Standalone Execution Term

A controller that runs without HA (`APEXLOAD_CONTROLLER_HA` unset, as on the
PaaS orchestrator) but dispatches to generators takes its own durable execution
lease from its store on every start: one replica, no contenders, a new and
higher execution generation each time. It is on by default with PostgreSQL.
With SQLite it is off unless `APEXLOAD_CONTROLLER_STANDALONE_TERM=true`: SQLite
serves every query on one connection, so a long query (a backup, a large
retention purge or import) can delay a lease renewal past its 30-second TTL.

The term gives a single controller the restart behavior of a one-replica HA
deployment:

- A run interrupted by a controller restart is finalized FAILED automatically
  once every generator it reached proves its work stopped, instead of staying
  STOPPING until an administrator attests.
- Generators never see generation-zero run supervision, whose expiry fences all
  later generation-zero work on that generator.
- Continue-policy runs can be adopted by the restarted controller when a
  wrapping key is configured.

Differences from HA: there is no wrapping-key contention gate and no follower
refresh of shared state. Recovery never steps down, because there is no
successor. Its housekeeping steps (generator drain states, script-recording,
capacity-binding and credential-attempt repair, CI snapshot cleanup and queued
CI recovery) log a warning and continue on failure, as a single controller's
boot always did. Reloading and adopting active runs must succeed.

Operational consequences:

- After a crash the new process waits for its predecessor's lease to expire
  (up to 30 seconds) before admitting work. Execution endpoints answer 503 and
  fleet autoscaling metrics are absent until then.
- If the store cannot answer a renewal within the lease TTL, the term is lost
  and active runs are stopped, as on an HA leader. Generators stop their load at
  the same deadline.
- **A generator fleet belongs to one controller (or one HA cluster). Never
  point two installations at the same generators.** Generators remember the
  highest execution generation they have accepted and refuse anything lower
  ("fenced by generation N"). A controller never fast-forwards past a
  generation higher than any lease its own store issued, because it cannot
  tell another installation's live term from its own past. But generations are
  only compared as numbers: an installation whose term is already higher is
  accepted by the generator and fences the other one's runs. A database
  restored, recreated or migrated behind its generators is refused the same
  way; reset those generators' state volumes as described in the next item.
- **Turning the term off is one-way for the generators it reached.** With
  `APEXLOAD_CONTROLLER_STANDALONE_TERM=false`, or after rolling back to a
  release without the term, the controller dispatches generation zero, which
  every generator that accepted a positive generation refuses ("legacy
  generation 0 is fenced"). Reset those generators' state volumes (their
  execution-epoch state under `APEXLOAD_GENERATOR_STATE_DIR`) first; this also
  clears their safety-exit journal.

The term is never used with HA or scale-out, which have their own leases, or by
a controller without generators.

### HA Controller Behavior

APEX Load can run multiple controller API replicas when they share PostgreSQL,
Redis/Valkey, and the configured archive backend. Execution is intentionally
single-owner even though read/API traffic is multi-replica. With
`APEXLOAD_CONTROLLER_HA=true`, a durable lease records an acquisition-specific
owner token, expiry, and monotonic generation. Execution-state writes verify the
owner/generation in the same database transaction; a newly elected replica stays
unadmitted until durable recovery finishes, and leadership loss synchronously
closes admission. A renewal continues the leader's term only while the lease
row still names its token: if the lease expired in the database before the
controller's own deadline and another controller held it meanwhile, the
renewal does not carry the term on under a later generation; the controller
steps down (ordinary loss handling), releases the lease, and contends afresh.
Its writes fenced by the lease owner alone are refused from that step-down on,
although the row names its token until the release.
Local runs and default `fail` policy distributed runs stop; armed `continue`
policy distributed runs can be handed off to a successor within the bounded
adoption grace.

The hand-off is the same on every way a term ends: a graceful shutdown, a
step-down because the lease could not be renewed before the controller's
local deadline (the watchdog, or renewals failing with an error), a renewal
refused because another controller holds the lease, a failed acquire-time
recovery (a panic included), a wrapping-key refusal, and an in-place term
rotation. The old leader detaches every run whose adoption checkpoint is
armed for the term that ended, without sending its generators a stop, and the
generators keep the load running under their orphan grace for the next
leader's adoption claim (this controller's own next term, if no other takes
the lease first). It logs `execution leadership ended; continue-policy runs
left to their generators for the next leader's adoption, without a stop` with
the number of runs. Every other run is stopped as before: fail-policy and
local runs, and a continue-policy run that is stopping, finalizing, under an
evacuation journal, or whose checkpoint is not armed for that term yet (an
adoption still in progress), because a successor could not prove the token its
generators hold. A stop that the generators refuse because their execution
term already lapsed is still logged as an error for those runs.

#### Requests that reach a follower

A request only the execution leader serves (starting, stopping, aborting,
creating or deleting runs, execution-plan and schedule changes, capacity
bindings and allocations, reverse generator connections, and the other
execution mutations) that reaches a replica that is not the admitted leader
(a follower, or a new leader still recovering) answers `503` with
`Retry-After: 1` and the body
`{"error": "...", "code": "not_execution_leader"}` (a start, a CI run start,
a run's telemetry policy change and an interrupted-run resolution also name
the `test_id`). A request that passed the leader check but finds the replica
no longer leading part-way (a CI run abort, a dataset import, a telemetry
policy change) gives the same answer. Retry it, against the active controller
if another one leads; the request changed nothing. The replica's access log records each such refusal
at `INFO` (`http request` with `status=503` and `code=not_execution_leader`),
never at `ERROR` or as an internal server error; every other `5xx` is still
logged at `ERROR`. Reads are served by every replica.

#### Multi-controller horizontal scale-out

When `APEXLOAD_CONTROLLER_SCALE_OUT=true` is enabled on top of HA (`APEXLOAD_CONTROLLER_HA=true`), PostgreSQL, and Redis/Valkey, controller execution scales horizontally across numbered execution slots (`0` through `APEXLOAD_CONTROLLER_MAX_SLOTS - 1`) plus warm standbys (`APEXLOAD_CONTROLLER_STANDBYS`, or dynamic slot opening/scale-in up to `max_slots` when `APEXLOAD_CONTROLLER_AUTOSCALING=true`):

- **Primary (slot `0`)** owns system settings, scenarios, scripts, projects, quota admissions (`max_vusers` / `max_concurrent_tests`), pool/target mutations, and autoscaling state (`controller_scale_state`). Only the slot `0` primary answers `200` on `/api/v1/system/execution-readiness` (workers and standbys answer `503`), so Kubernetes active-leader Services route primary traffic to slot `0`.
- **Workers (slots `1..N-1`)** hold independent per-slot leases (`controller-execution-slot-<slot>`) with disjoint generator fleets and execute runs and interactive replay/recorder sessions placed on their slot.
- **1-hop peer forwarding and authentication:** Non-owner controllers forward slot-scoped mutations 1 hop to the slot holder's `APEXLOAD_CONTROLLER_INTERNAL_ADDR` using HMAC-signed internal headers backed by `APEXLOAD_CONTROLLER_PEER_KEY_FILE`, over TLS in production (see [Controller peer transport security](#controller-peer-transport-security)). Client requests still answer retryable `503` when no admitted owner exists or an in-flight handoff is underway.
- **Peer-signing upgrades (`apexload-peer-v4`):** Replicas require replay-protected `apexload-peer-v4` envelopes (request nonce, a named target controller, body SHA-256 on internal commands, host/header digests, and the sender's role, slot, lease generation and full lease owner token) and reject older envelope versions (`v1`-`v3`) with `401`, so builds on different envelope versions refuse each other. Responses are signed with the exact key that verified the request and carry `X-APEXLoad-Peer-Response-Key-ID`. During upgrades across peer-auth revisions or Phase 5 hardening (schema `v113 -> v114`, including worker-term-fenced quota RPCs requiring `worker_slot` + `execution_generation` and migration `114`'s `live_tables` worker-slot trigger guard), drain active worker slots (`POST /api/v1/system/controllers/slots/{slot}/drain` or set `max_slots = 1`) before rolling controllers, or deploy all controller replicas together before opening worker slots. For the ordered procedure, see [Upgrading an existing install to this release](#upgrading-an-existing-install-to-this-release).
- **Dedicated peer port (`APEXLOAD_CONTROLLER_PEER_ADDR`):** With scale-out on, the controller serves internal commands and forwarded requests on a dedicated peer listener, `:8090` unless `APEXLOAD_CONTROLLER_PEER_ADDR` names another `host:port` (Helm `controller.scaleOut.peerPort`, default `8090`; the Kustomize `*-scaleout` overlays set `:8090`), and advertises it as its internal address. The peer port answers `404`, before reading the body, to every request (WebSocket upgrades included) that does not carry a peer envelope, and `401` to one whose envelope does not verify, so it never serves the API to anything but a verified peer. The controller refuses to start when the peer port is the API port (`APEXLOAD_ADDR`) or the metrics port (`APEXLOAD_METRICS_ADDR`); ports are compared, so `:8090`, `0.0.0.0:8090` and `[::]:8090` all collide. `APEXLOAD_CONTROLLER_PEER_ADDR=api` (any case) opts out: there is no peer listener and the API port carries the peer hop (the Docker Compose HA lab uses this). With scale-out off there is no peer listener whatever the variable says: the API port strips any `X-APEXLoad-Peer-*` headers and serves the request as an ordinary one, except that a request to `/internal/v1/commands/` carrying them is refused with `401` (any other path, other `/internal/` paths included, is served with the headers stripped). With the dedicated peer listener on, the API port answers `404` for every `/internal/` path in any encoding and `421` for any other request that carries `X-APEXLoad-Peer-*` headers (a peer sent to the wrong port; nothing runs). The address must not be a loopback host, and an `APEXLOAD_CONTROLLER_INTERNAL_ADDR` override that names this controller itself (its pod IP, a local address, loopback, or an empty/wildcard host) must use the peer port (or set `APEXLOAD_CONTROLLER_PEER_ADDR=api`) or the controller refuses to start; an override naming another host (a NAT or proxy in front of the peer port) may use a different port and only logs a warning. The peer port accepts connections only once the controller has finished starting. No Service exposes the peer port, and the NetworkPolicy admits only controller pods to it; that is defence in depth, not a substitute for peer TLS. With the `api` opt-out, the API port carries the peer hop and refuses `/internal/` requests that lack a valid envelope. Moving a running fleet onto the peer port (including a fleet that left `APEXLOAD_CONTROLLER_PEER_ADDR` unset, which now means `:8090`) is an envelope-incompatible change in practice (old pods advertise the API port): deploy all controller replicas together. Internal commands that change state are written to the audit trail as `system.peer_command` (command, sending controller, role, slot, lease generation, outcome, and the causing user when the command carries one); high-frequency telemetry (`record-clock-observation`, `report-scaleout-demand`) is audited only when its sender is refused authorization (`403`); the handlers' own refusals of these two commands (`409` owner mismatch for a clock observation, `400` for an unsupported demand reason) are not audited. A receiver whose replay cache is full answers `503` with `X-APEXLoad-Peer-Busy: 1` before running anything; senders retry rather than treating it as a key or response failure.
- **Peer key rotation:** Every controller hot-reloads `APEXLOAD_CONTROLLER_PEER_KEY_FILE` (JSON `{"active": "<base64>", "previous": "<base64>"}`; a bare key of at least 32 bytes, raw or base64, is an `active`-only ring), so rotation needs no restart. Rotate in three steps, waiting after each until every controller pod sees the new Secret content (the kubelet projects Secret updates within about a minute; check `kubectl exec` or the pod's mounted file):
  1. **Stage:** set `previous` to the NEW key and keep `active` as the current key everywhere. Every controller now accepts both keys and still signs with the current one.
  2. **Promote:** swap them: `active` = NEW key, `previous` = OLD key. Controllers start signing with the new key in whatever order they reload; each one still accepts the old key, and every response is signed with the key that verified its request, so a sender that has not reloaded yet still verifies the answer.
  3. **Retire:** remove `previous` (or set it to an empty string) once every controller has promoted. Requests signed with the old key are then refused.

  Controllers always sign with `active` (key id `active`); a receiver verifies with its `active` key and then its `previous` key, and signs each response with the key that verified the request. That is why `previous` must hold the NEW key before any controller signs with it (step 1), and the OLD key until every controller signs with the new one (step 3). Skipping step 1 refuses, until the receiver reloads, every request a promoted controller sends to one that has not reloaded yet. A receiver that cannot verify a request answers `401` with `X-APEXLoad-Peer-Auth-Failed: 1` and re-reads its key file at once; the sender re-reads its own key file and answers its client a retryable `503`, so a short mismatch during a rollout costs retries, not lost writes.

  Truncating the key file revokes the ring at once (all peer traffic fails closed with `503` to clients).
- **Peer clock skew:** Every envelope carries the sender's Unix time; a receiver refuses one more than 60 seconds away from its own clock (either direction) with the same `401`/`503` as a key mismatch, and remembers each accepted nonce for that window only. A controller whose clock drifts past 60 seconds therefore fails every forward and internal command in both directions, while its own API and its own slot keep working. To diagnose: when peer forwards fail with `503` but `GET /api/v1/system/controllers` shows every controller live and the key files match, compare clocks (`kubectl exec <pod> -- date -u +%s` on each controller pod, or the node's `chronyc tracking` / `timedatectl`). To fix: repair time synchronization on the node (NTP/chrony; on AKS and EKS nodes use the platform time source), or cordon the node and let the pod reschedule. No controller restart or key change is needed: envelopes are accepted again as soon as the clocks agree. Keep node clocks within a few seconds: the 60-second window is a ceiling, not a target.
- **Operator inspection and manual slot drain/resume:** Query live slot holders, load scores, and `scale_state` via `GET /api/v1/system/controllers`. Drain a worker slot (`slot >= 1`) with `POST /api/v1/system/controllers/slots/{slot}/drain` (new placements stop immediately while in-flight runs finish to durable archive cleanup before retirement) and re-open it with `POST /api/v1/system/controllers/slots/{slot}/resume`.
- **Archive work of a dead worker slot:** When a worker slot's lease term has ended (expired past the fence headroom, then terminated) while a terminal run on it still has archive work, the primary (slot `0`) takes that work over and the run moves to slot `0`, so the run reports `execution_slot` `0` from then on. With shared archive staging (`archiveStaging.persistence.enabled`, which sets `APEXLOAD_ARCHIVE_STAGING_DIR` inside the archive directory) the primary collects the run in the worker slot's archive directory, where the worker's cached sources are; with per-pod staging it collects in its own. A staging directory set outside the archive directory counts as per-pod, and the controller logs a warning once. With per-pod staging, a merged source the dead worker had already committed on its own volume (`_slots/slot-<n>/remote/<run id>`) is neither published nor removed automatically, even if that volume serves the slot again, because the run now belongs to the primary; delete it by hand once the run's archive is published.

#### Controller peer transport security

The peer hop carries forwarded user requests, with the user's credentials and
bodies, and internal commands. The HMAC envelope proves the sender, but a
controller sends the whole request before the receiver proves anything, so
only TLS verified against a peer CA (or a mesh's mutual TLS) keeps a request
from reaching whatever answers at a peer address. With scale-out on:

- **Production rule:** with `APEXLOAD_ENV=production` (or `prod`) the
  controller refuses to start unless `APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true`,
  or all of these hold: the listener that serves the peer hop serves TLS, the
  peer scheme is `https`, and `APEXLOAD_CONTROLLER_PEER_CA_FILE` is set. The
  Helm chart always runs with `APEXLOAD_ENV=production`, so it fails rendering
  unless `controller.scaleOut.peerMeshMTLS=true`, or
  `controller.scaleOut.peerCASecretName` is set together with one of the two
  TLS values below. The Kustomize `*-scaleout`
  overlays wire peer TLS from the Secret `apexload-controller-peer-tls`.
  Outside production the controller starts over plain HTTP and logs one
  warning. Plain HTTP between controllers is not allowed in production, even
  behind the NetworkPolicy.
- **Peer certificate:** `APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE` and
  `APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE` (both or neither; the pair is loaded
  at startup) are served by the dedicated peer listener only; the public API
  listener and its probes stay plain HTTP behind the ingress. Without them the
  peer listener serves the controller's own `APEXLOAD_CONTROLLER_TLS_CERT_FILE`,
  if set. With the `api` opt-out the API listener serves the peer hop, so only
  `APEXLOAD_CONTROLLER_TLS_CERT_FILE` applies and setting the peer-only pair is
  a startup error. In Helm (set one, not both; both fails rendering):
  - `controller.scaleOut.peerListenerTLSSecretName` (recommended) sets the
    peer-only pair, so only the peer hop is secured and the API port, its
    probes and the ingress backend stay plain HTTP.
  - `controller.scaleOut.peerTLSSecretName` is controller-wide TLS, as in
    earlier releases: it sets `APEXLOAD_CONTROLLER_TLS_CERT_FILE`, so the API
    port serves HTTPS (the probes use HTTPS and an NGINX ingress gets
    `backend-protocol: HTTPS`) and the peer listener serves the same
    certificate.
- **Scheme:** `APEXLOAD_CONTROLLER_PEER_SCHEME` defaults to `http`. When the
  listener that serves the peer hop serves TLS, peers use `https` by default
  and `APEXLOAD_CONTROLLER_PEER_SCHEME=http` is a startup error. Setting
  `APEXLOAD_CONTROLLER_PEER_CA_FILE` or
  `APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME` also makes peers dial `https`,
  whatever the scheme says. An `APEXLOAD_CONTROLLER_INTERNAL_ADDR` override
  does not change this.
- **Verification:** peers verify the certificate against
  `APEXLOAD_CONTROLLER_PEER_CA_FILE` only (not the system roots), under the
  name `APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME`, because they dial Pod IPs.
  Helm defaults that name to `apexload-controller.<namespace>.svc.cluster.local`
  when `peerListenerTLSSecretName` or `peerTLSSecretName` is set, and with
  either it defaults the scheme to `https` and fails rendering on
  `peerScheme: http`; the overlays set
  `apexload-controller.apexload.svc.cluster.local`. A peer whose certificate
  does not chain to the CA fails the handshake before any request byte is sent.
- **Service mesh alternative:** when Istio, Linkerd or another mesh enforces
  mutual TLS (STRICT mode) between controller pods on the peer port, set
  `APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true` (Helm
  `controller.scaleOut.peerMeshMTLS=true`) instead. The controller cannot check
  the mesh; the setting is the operator's attestation. Application TLS inside
  the mesh also works.

Create the certificates once per fleet; every controller serves the same
certificate and trusts the same CA. The certificate needs the DNS SAN peers
verify (`apexload-controller.<namespace>.svc.cluster.local`, or your
`peerTLSServerName`) and the `serverAuth` extended key usage; no IP SANs are
needed. With `openssl` and a private CA used only for this hop (namespace
`apexload`):

```bash
openssl req -x509 -new -nodes -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 \
  -days 3650 -subj "/CN=apexload-controller-peer-ca" \
  -addext "basicConstraints=critical,CA:TRUE" \
  -addext "keyUsage=critical,keyCertSign,cRLSign" -keyout ca.key -out ca.crt
openssl req -new -nodes -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 \
  -subj "/CN=apexload-controller.apexload.svc.cluster.local" -keyout tls.key -out tls.csr
cat > peer-ext.cnf <<'EOF'
subjectAltName=DNS:apexload-controller.apexload.svc.cluster.local
extendedKeyUsage=serverAuth
keyUsage=critical,digitalSignature
EOF
openssl x509 -req -in tls.csr -CA ca.crt -CAkey ca.key -CAcreateserial \
  -days 365 -extfile peer-ext.cnf -out tls.crt
kubectl -n apexload create secret generic apexload-controller-peer-tls \
  --from-file=tls.crt --from-file=tls.key --from-file=ca.crt
```

Keep `ca.key` out of the cluster. With cert-manager, issue a `Certificate`
with `secretName: apexload-controller-peer-tls`, `dnsNames` set to the SAN
above and `usages: [server auth]` from a CA `Issuer`; cert-manager writes
`tls.crt`, `tls.key` and `ca.crt` into the Secret. For Helm, point both
`controller.scaleOut.peerListenerTLSSecretName` and
`controller.scaleOut.peerCASecretName` at that Secret (`peerCASecretKey`
defaults to `ca.crt`), or use `peerTLSSecretName` instead of
`peerListenerTLSSecretName` for controller-wide TLS. Each overlay's
`peer-tls-secret.example.yaml` has the same recipes.

At startup the controller refuses an `APEXLOAD_CONTROLLER_PEER_CA_FILE` it
cannot read or that holds no certificate, and checks that the certificate it
serves on the peer hop chains to that CA and covers
`APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME` (without a server name, the host
of the address the controller advertises to its peers:
`APEXLOAD_CONTROLLER_INTERNAL_ADDR`, else the host of the listener serving the
peer hop, with an empty or unspecified host replaced by the pod IP). A
mismatch refuses to start in production and logs a warning elsewhere. With
`APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true`, a TLS peer listener without a peer
CA file logs a warning: peers would then verify it against the system roots.

The dedicated peer listener re-reads its certificate and key when the files
change (checked at most once a second, on new connections), so a renewal by
cert-manager or a Secret update reaches it without a restart. A pair that
does not load, or that fails the startup check above against the peer CA
read at startup, is not served: the previous pair stays in service and a
warning is logged. The peer CA
file, and the controller-wide certificate on the API port, are read at
startup: after changing them, restart the controller Deployment. To change
the CA, put both CAs in `ca.crt`, roll, replace the certificate, then drop the
old CA and roll again.

**Switching an existing scale-out fleet to peer TLS, or onto the dedicated
peer port.** During a rolling update, controllers of both versions forward to
each other. A new controller's `https` forward to an old plain-HTTP
controller fails its handshake before sending anything (the client gets a
retryable `503`), but an old controller's plain-HTTP forward to a new
controller sends the request, with the user's credentials, before the new
controller refuses it. The same mixed window occurs when an upgrade moves the
peer hop from the API port to the `:8090` default (old controllers advertise
the API port, which new controllers refuse for peer requests). As with
[envelope upgrades](#multi-controller-horizontal-scale-out), keep the two versions from
forwarding to each other:

1. Set `controller_scaling.max_slots = 1` (`PUT /api/v1/system/settings` or
   **Settings → Controllers**) and drain every worker slot
   (`POST /api/v1/system/controllers/slots/{slot}/drain`); wait until
   `GET /api/v1/system/controllers` shows `scale_state.desired_slots` at `1`, empty `draining_slots`, `manual_drain_slots` and `retired_slots`,
   and no entry in `controllers` with an `execution_slot` of `1` or more. (With
   `max_slots` lowered first, an idle drained slot is dropped from every list
   rather than shown as retired.)
2. Scale the controller Deployment to one replica
   (`kubectl -n apexload scale deployment/apexload-controller --replicas=1`;
   with controller autoscaling, pause the controller `ScaledObject` first with
   the annotation `autoscaling.keda.sh/paused-replicas: "1"`). Once one
   controller remains, it holds slot 0 and forwards no slot work. For no mixed window
   at all, scale to zero instead and accept a short outage (the `Recreate`
   pattern); with controller autoscaling, set the annotation to `"0"`
   instead, since KEDA holds the Deployment at the paused count.

   Scaling to one can remove the primary. In fixed mode, and behind a KEDA
   pause, nothing sets `controller.kubernetes.io/pod-deletion-cost` on the
   slot `0` holder, so the ReplicaSet may delete it; its runs in flight then
   fail over according to their policy. To keep it, find its pod first: in
   `GET /api/v1/system/controllers`, the `controllers` entry with an
   `execution_slot` of `0` has an `id` of `<pod name>/<UUID>` (unless
   `APEXLOAD_CONTROLLER_ID` is set). Then either wait until the runs on
   slot `0` have finished, or give that pod a higher deletion cost than the
   others before you scale, and before you set the pause annotation, which
   makes KEDA scale the Deployment itself:

   ```bash
   kubectl -n apexload annotate pod <pod name> \
     controller.kubernetes.io/pod-deletion-cost=1000 --overwrite
   ```

   A controller clears that annotation from its own pod only when it
   starts, so it stays until the roll replaces the pod.
3. Create the peer TLS Secret, then roll: `helm upgrade` (in fixed mode it
   restores the replica count; with controller autoscaling KEDA keeps the
   paused count, so after a pause at `"0"` set the annotation to `"1"` once
   the roll is applied) or render and apply the `*-scaleout` overlay with
   its render script (a raw `kubectl apply -k` leaves placeholders; see the
   overlay's README) and scale back up. With a
   `RollingUpdate` strategy (the Helm chart's HA default), the restored
   replicas start before the remaining old controller is replaced, so for a
   short time new TLS controllers run beside the old plain-HTTP primary: the
   mutations they forward to it get retryable `503`s, and the old primary's
   internal commands to them are refused. For no window at all, scale to
   zero in step 2.
4. When every replica runs the new configuration and is ready, remove the
   pause annotation and restore `controller_scaling.max_slots`.

#### Execution-plan runs that lose their lease part-way

Running an execution plan (`POST /api/v1/execution-plans/{id}/runs`, or a plan
schedule) writes the plan run's record before it creates any test. If the
leader's term ends, or the controller cannot read the execution lease, after
that record exists, the answer still says what happens to the run. An error
means none of the run's tests runs. A run that will execute is answered with
the run (`200`, status `running` while it is still being finished), never
with an error, so retrying cannot start the plan twice.

The controller answers with an error only after it has made that answer hold
durably. Before it answers, it re-reads the execution lease (with a backoff of
up to about 1.5 s when a read fails) and, with its term confirmed, writes one
of these:

- a mark on the run record that makes every controller roll the run back;
- for a sequential run that has not launched an entry, the run closed;
- if the record's create failed and never landed, a closed record in its place.

If the lease stays unreadable, the term has ended, or that write fails,
recovery will continue the run. The caller then gets the run, still `running`,
not an error. That needs a run that may exist: when the record's create failed
and the record cannot be read, the run goes on only on PostgreSQL, where the
create may have committed although its reply was lost. On SQLite a create that
failed (disk full, read-only database, busy timeout) wrote nothing, so the
caller gets the error, and a scheduled occurrence stays `materializing` and is
started again, under the same run id, by a later scheduler sweep.

- **Sequential plan.** Once its record exists, the run is answered with:
  recovery (the same leader's, once the lease can be read again, or the next
  leader's) launches it. An error answer means the controller failed or
  closed the run. Only if the term ends before that failure is written can
  the next leader still resume the run. This includes a record whose create
  committed although its reply, and the reads that reconcile it, were lost.
- **Parallel plan, materialization cannot go on** (its last write refused or
  lost to another write, a staged test that cannot be ended, the lease
  unreadable for a moment). With the abandonment mark written, the controller
  rolls the run back. Every test it created ends `FAILED`, no further test
  is created and nothing is started. Every entry fails with
  `materialization rolled back: the request that started this run failed`,
  and the approval is not consumed. The caller gets an error (usually `503`),
  and a scheduled occurrence is recorded failed. Any controller that recovers
  the run later finishes the rollback.
- **Parallel plan, term ended, lease unreadable for the whole backoff, or the
  reply to its last write lost.** The controller cannot make an error answer
  hold. The next leader's recovery (or this controller's, once the lease can
  be read, or its own retry of the lost write) finishes the run and starts its
  tests. The caller gets the run, not an error. The retry of a lost last write
  keeps going while the lease cannot be read and stops only once the term is
  known to have ended: if that write did commit, the run already reads
  `completed`, recovery passes over it, and only the retry starts its tests.
  If the term ends before the retry gets through, those tests stay `QUEUED`
  and must be started or deleted by an operator.

The run a start answers with is the run as it stood when the answer was made.
A run still being finished reads `running`, with its entries `pending` and
none counted in `created`. Read the run again
(`GET /api/v1/execution-plans/{id}/runs/{runId}`) for its entries' outcomes.
An entry the answer did not report as created may still be created and run.

When the start that a plan approval funded is rolled back, the approval stays
`approved`, claimed by the rolled-back run, and is not consumed. It cannot fund
another run, so starting the plan again needs a new approval (the start
answers `blocked` with a new pending approval).

When recovery finishes an interrupted parallel run, a test a user stopped
before it started fails its entry with that stop, and the run's other entries
start; the run ends `failed`, and a scheduled occurrence for it is recorded
materialized. **Stop plan** on an interrupted parallel run (its record still
`running`) first records the stop on the run, then closes it: every staged
test ends `ABORTED`, no test is created or started, every open entry is
skipped with the stop, and the run ends `halted` (shown as stopped). If the
close does not complete, any controller that recovers the run later
finishes it as stopped. A staged test that was deleted, not stopped, cannot
be told from one that was never created, and recovery creates it again.

**Rolling upgrades.** Controllers older than this release do not know the
abandonment mark (`parallel-materialization-abandoned`) or the stop recorded on
a running parallel run. If one of them becomes leader during a rolling
upgrade, it continues such a run as an interrupted one and starts its tests,
although the caller got an error or the plan was stopped. Upgrade every
controller replica before relying on these answers, or stop plan runs while
replicas of mixed versions run.

The execution owner gates scenario and execution-plan materialization, queued-run
promotion/reconciliation, provisioning recovery, usage-accounting cadence,
archive finalization recovery, and retention mutations. Scenario occurrence and
plan-run uniqueness/CAS fences remain in place as a second layer. Observational
work such as read serving and generator inventory probes may run per replica.
In Kubernetes, execution/CI mutations and reverse-connect load generators use the
selectorless active Service; its EndpointSlice publisher is fenced by the same
durable owner and generation when `APEXLOAD_ACTIVE_ENDPOINT_SLICE` is set
(requires `APEXLOAD_CONTROLLER_HA=true` alongside `APEXLOAD_POD_NAMESPACE`,
`APEXLOAD_POD_NAME`, and `APEXLOAD_POD_IP`). Optional active-endpoint overrides
are `APEXLOAD_ACTIVE_ENDPOINT_SERVICE` (defaults to the `APEXLOAD_ACTIVE_ENDPOINT_SLICE`
name), `APEXLOAD_ACTIVE_ENDPOINT_TOKEN_FILE`, and `APEXLOAD_ACTIVE_ENDPOINT_CA_FILE`.

This implementation does not by itself certify an AKS deployment. Keep one
controller by default. Before enabling multiple production replicas, pass a real
pod-termination/network-disruption exercise with PostgreSQL, Redis, the object
archive backend, and generators. The deterministic repository soak is described
in the AKS README [Integration readiness](../deployments/k8s/aks/README.md#integration-readiness) section and is a process-loss simulation, not that
production evidence.

#### Follower run refresh and run-write throughput

Followers no longer list every run on each refresh. Triggers on `tests` append a
`run_change_log` row for every run insert, delete and change (telemetry
checkpoints excepted), stamped with the `run_change_revision` counter, and a
follower reads only the runs logged since its cursor. An idle follower refresh is
one statement (two while a run it had to skip, because a local runtime or an
in-flight operation owned it, waits to be read again). A follower reloads every
run when its cursor falls behind the 24-hour log horizon, when more than 5,000
entries are pending, when it gains or loses leadership, and every 5 minutes as a
reconcile. The leader prunes log rows older than 24 hours every 10 minutes.

On PostgreSQL this has a cost the operator should know:

- **Tracked run writes serialize.** Each committing transaction that changes a run
  takes the `run_change_revision` row lock at commit, and, just before it, the
  `scheduler_content_revision` and `start_admission_revision` rows. Measured on
  a shared development container with 16 concurrent writers, the ceiling was
  about 1,500 to 2,800 run writes per second, and about 6,300 on an otherwise idle
  one, against about 22,000 for untracked writes (telemetry checkpoint writes are
  untracked and not affected).
- **Run writes wait behind run starts and editor commits.** A run start holds the
  scheduler and admission rows from its admission check until it commits, and a
  script, scenario or schedule save holds the scheduler row while it commits;
  a run write committing meanwhile waits for them.
- **Why the extra locks.** Deferred triggers take their counter rows at commit in
  the order the transaction wrote its tables. A transaction that writes a run
  before an admission-tracked table (for example a capacity binding: `tests` then
  `capacity_reservations`) would otherwise take `run_change_revision` before
  `start_admission_revision` while a run start takes them the other way round,
  and the two deadlock. Taking the two other counters first keeps
  `run_change_revision` last in every transaction.

- **A VUser rescale can briefly stall the leader.** A VUser scale save (each ramp
  step and each goal-controller adjustment) is written while the controller holds
  its runner lock, so the scale's durable state and the in-memory run cannot
  diverge. When it commits behind a run start or an editor commit holding the
  scheduler or admission counter, every request that needs the runner lock waits
  with it. The wait is typically milliseconds; as an upper illustration, a run
  write waited 303 ms behind a counter held for 300 ms in a test.
- **Deletes take the counters in order.** Run, project, scenario and schedule
  deletes lock the scheduler counter, then the admission counter, just before
  they commit, so a delete cannot take them in the opposite order to a run start
  or a run write.

All reconciler loops must be idempotent:

- Schedule materialization uses a uniqueness key of `(schedule_id, planned_fire_time)` before creating a run.
- Queued-run reconciliation reads current status before mutating and only transitions from valid predecessor states.
- Generator inventory reconciliation replaces observations rather than accumulating stale capacity.
- Archive retention never rewrites completed manifests; it only updates retention metadata or removes eligible artifacts after policy checks.

### Controller Sizing & Capacity Calibration

The Helm chart's default controller pod limits are `2` vCPU (`requests: 500m`), `4 GiB` memory (`requests: 1Gi`), and `GOMEMLIMIT` derived at 90% (`3,865,470,566` bytes). Under multi-controller scale-out (design target: `50–100` concurrent runs across `4–8` execution slots and `~100` concurrent interactive users), each controller exports normalized load signals (`apexload_controller_load_component{component=...}` on its metrics endpoint) and an overall `apexload_controller_load_score` (max across CPU, heap, active metric streams, excess distributed fan-out lag above the 1,000 ms publish gate, WebSocket clients, hosted debug/replay/recording sessions, and DB pool wait/utilization).

> **Status: uncalibrated (indicative only).** The run below is a developer-workstation smoke measurement, not a capacity calibration, and the shipped `controller_scaling` defaults are **provisional**. Limits of this evidence:
>
> - It ran on a laptop (`darwin/arm64`, `GOMAXPROCS=2`), not on deployment-class controller nodes, with one controller process; no multi-controller fleet was measured.
> - The `shipped` profile sizes each tier from the configured per-slot caps (`64` streams, `32` sessions), so the `Streams Ratio`, `Sessions Ratio` and `Score` columns are configured inputs (runs ÷ cap), not measured saturation. The defaults below match the rows by construction; they are not derived from them.
> - Before `saturation_slot` no measured resource approached its limit (heap at most `231.97 MiB` of a `3.6 GiB` limit, CPU ratio at most `0.1172`, DB pool `0/20`). At `saturation_slot` the DB pool saturates because the harness adds `32` dedicated DB read workers, and the `0.00` fan-out figures are a sampling artifact of that contention, not a measured throughput collapse.
>
> Treat the thresholds as starting points. Re-run the harness on the target node type (command below) and revise the defaults before relying on them for sizing.

Indicative measurement (`go run ./cmd/apexbench controller -profile shipped -postgres-url "$PG" -redis-url "$REDIS" -isolate-generators=true -format markdown`):

- **Measured Date (UTC):** `2026-12-09T09:47:41Z`
- **Commit:** `7ffee4806ea5`
- **Hardware & Runtime:** `darwin/arm64`, `14` logical CPUs, `GOMAXPROCS=2`, `GOMEMLIMIT=3865470566` bytes (`3.6 GiB`)
- **Topology & Stores:** `out-of-process` child helper running the loopback HTTP target, 2 gRPC generator servers, and WebSocket client drains separately from the controller runtime; real PostgreSQL (`max_open_conns=20`) and real Redis Pub/Sub (`1s` metrics cadence, `2` groups/generators per distributed run)

| Tier | Runs | Streams | Sessions | WS | Heap Inuse (MiB) | CPU Ratio | DB InUse/Max | WS Ratio | Streams Ratio | Sessions Ratio | Fanout (msg/s / KiB/s) | Score | State |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- | ---: | ---: | ---: | ---: | ---: | --- |
| `idle` | 0 | 0 | 0 | 10 | 32.80 | 0.0021 | 0/20 | 0.010 | 0.000 | 0.000 | 0.00 / 0.00 | 0.010 | `accepting` |
| `moderate` | 8 | 16 | 8 | 64 | 45.33 | 0.0279 | 0/20 | 0.062 | 0.250 | 0.250 | 19.60 / 69.04 | 0.250 | `accepting` |
| `recovery_edge` | 20 | 40 | 20 | 128 | 79.98 | 0.0521 | 0/20 | 0.125 | 0.625 | 0.625 | 39.20 / 196.28 | 0.625 | `accepting` |
| `placement_knee` | 24 | 48 | 24 | 256 | 154.10 | 0.0811 | 0/20 | 0.250 | 0.750 | 0.750 | 45.60 / 295.24 | 0.750 | `saturated` |
| `scaleout_knee` | 26 | 52 | 26 | 512 | 231.97 | 0.1172 | 0/20 | 0.500 | 0.812 | 0.812 | 42.39 / 322.70 | 0.812 | `saturated` |
| `saturation_slot` | 32 | 64 | 32 | 896 | 538.51 | 0.9338 | 20/20 | 0.875 | 1.000 | 1.000 | 0.00 / 0.00 | 1.000 | `saturated` |

How the provisional shipped defaults (`controller_scaling` in `GET`/`PUT /api/v1/system/settings`) line up with the rows. These are design choices checked against the run, not values derived from measured saturation:

- **`max_active_metric_streams_per_slot = 64` and `max_hosted_sessions_per_slot = 32`:** At `saturation_slot` (`32` runs = `64` streams, `32` hosted sessions, `896` WebSocket clients, and `32` concurrent API/DB read workers), `Streams Ratio` reaches `1.000` (`64/64`), `Sessions Ratio` reaches `1.000` (`32/32`), `DB InUse/Max` saturates at `20/20` (`db_pool_wait = 1.000`), `WS Ratio` reaches `0.875` (`896/1024`), and isolated controller `CPU Ratio` rises from `0.1172` (`scaleout_knee`) to `0.9338` while fan-out flush throughput samples `0.00 msg/s` under the harness's DB pool contention. The `64`/`32` caps are design limits; this run does not show that a slot saturates there.
- **`placement_threshold = 0.75`:** Matches `placement_knee` (`48` streams = `0.750`, `24` sessions = `0.750`, `154.10 MiB` heap, `0.0811` CPU), stopping new test/session placements onto a slot once `score >= 0.75` while `~25%` pool and stream headroom remain for active runs to finish cleanly (`State` transitions from `accepting` at `recovery_edge` `0.625` to `saturated` at `0.750`).
- **`scale_out_threshold = 0.80`:** Matches `scaleout_knee` (`52` streams = `0.812`, `26` sessions = `0.812`, `42.39 msg/s` / `322.70 KiB/s` Redis fan-out), steering the fleet to spin up the next slot before crossing into `saturation_slot` (`CPU 0.9338`, `DB 20/20`).
- **`release_hysteresis = 0.10`:** Clears `saturated` back to `accepting` at `<= 0.65` (`placement_threshold - release_hysteresis`), matching `recovery_edge` (`40` streams / `20` sessions, `score = 0.625`, `CPU = 0.0521`) so minor load oscillation near `0.75` cannot flap placement or autoscaling (`scale_out_cooldown_seconds = 60`, `scale_in_cooldown_seconds = 300`).

Shared-dependency sizing, WP3.7 assessment, and Kubernetes overlay prerequisites:

- **PostgreSQL connection budget:** size `max_connections` above `(APEXLOAD_DATABASE_MAX_OPEN_CONNS + 2) * (controller_max_slots + standby_replicas) + headroom` (for the dedicated 2-connection execution lease pool alongside the primary pool; e.g., at default `APEXLOAD_DATABASE_MAX_OPEN_CONNS=20`, `8` active slots + `1` standby reserve up to `22 * 9 = 198` connections).
- **Redis/Valkey single-channel fan-out (WP3.7 decision):** measured peak publish volume at `26` active runs per slot is `322.70 KiB/s` (`42.39 msg/s`, or `~12.41 KiB/s` per run over real Redis), projecting `1,241.15 KiB/s` (`~1.21 MiB/s`) across `100` concurrent runs (`~1%` of 1 Gbps pod networking). The single shared fan-out channel remains adequate through `50–100` concurrent runs across `4–8` slots; per-test Redis channels (WP3.7) are not needed.
- **Peer HMAC Secret & Kustomize `*-scaleout` overlays:** Helm (`controller.scaleOut.enabled=true`) and Kustomize (`aks-scaleout`, `eks-scaleout`, `onprem-scaleout`) do not generate the controller peer HMAC Secret so every replica shares one key; create `controller.scaleOut.peerSecretName` (default `apexload-controller-peer`, key `peer.key`) out-of-band before deploy/upgrade (Helm rendering fails closed if omitted). The same holds for the peer TLS Secret (`apexload-controller-peer-tls` in the overlays; `peerListenerTLSSecretName` or `peerTLSSecretName`, plus `peerCASecretName`, in Helm) unless a service mesh provides mutual TLS; see [Controller peer transport security](#controller-peer-transport-security). All Kustomize `*-scaleout` overlays are fixed-mode reference manifests (they leave `APEXLOAD_CONTROLLER_AUTOSCALING` unset, so it is `false`: `3` controller replicas for `APEXLOAD_CONTROLLER_MAX_SLOTS=2` plus `APEXLOAD_CONTROLLER_STANDBYS=1`). `aks-scaleout` and `eks-scaleout` scale each worker slot's generator StatefulSet with a KEDA `ScaledObject` from `0`; `onprem-scaleout` ships no KEDA `ScaledObject`s, runs `apexload-generator-slot-1` at `replicas: 2` and `slot-2`..`slot-7` at `replicas: 0`, so on-prem operators size static worker fleets explicitly. Each overlay's README ([aks-scaleout](../deployments/k8s/aks-scaleout/README.md), [eks-scaleout](../deployments/k8s/eks-scaleout/README.md), [onprem-scaleout](../deployments/k8s/onprem-scaleout/README.md)) lists the Secrets it expects and how to apply it.

To re-run controller capacity calibration on updated hardware or target limits (adding `-redis-url` for real Redis Pub/Sub and `-isolate-generators=true` to keep generators out-of-process):

```bash
go run ./cmd/apexbench controller -profile shipped -postgres-url "$APEXLOAD_TEST_POSTGRES_URL" -redis-url "$APEXLOAD_REDIS_URL" -isolate-generators=true -format markdown
```

### Operating run continuity

`assignment.failover_policy` defaults to `fail`. Opt-in `continue` requires a
distributed run, HA execution fencing backed by shared PostgreSQL, and a key
wrapper that every successor can use to open the persisted adoption credential.
Check launch warnings and the run's public `continuity.armed` state; selecting
`continue` alone does not establish recoverability. Local VUsers stop with their
controller. Generator adoption capability and the exact persisted run lineage
must be accepted by the successor.

During bounded orphan grace, surviving generators continue load and retain local
artifacts. A higher-generation claim adopts the existing work and rotates its
supervision token; it does not replay the start. Expired grace or rejected
adoption follows fail-closed cleanup. Preserve generator epoch high-water state,
controller checkpoints, wrapping keys and retained archive sources across
restarts; never erase a fence to make adoption succeed. A replacement pod cannot
restore the old goroutines or protocol sessions from a volume.

A generator that is still draining a fenced run of an older term (for example a
`fail` policy run it had to stop) applies an adoption claim but answers that the
term is not accepted yet, with `execution generation changed or fencing did not
complete`. The new leader sends the same claim again, within its 15-second claim
budget, until the generator accepts it. The repeated claim confirms the adoption
the generator already made, so the run is not failed for this answer. If the
generator still has not accepted when the budget ends, the run stays
`STOPPING` with a `FAILED` outcome until that generator confirms it stopped the
run.

While the new leader adopts a run, reads of the run and reloads of stored runs
never replace the leader's in-memory copy of it. Afterwards, a stored row read
before the new term was recorded never replaces that copy either. If an adopted run still cannot be bound to the new term, the leader
logs `adopted run changed before its handles were installed` and holds the run
as interrupted with a `FAILED` outcome. The settle loop then replays that
adoption, stops whatever the generators still run, and fails the run. An
administrator's attestation also ends it. Such a run is never left `RUNNING`
with no owner.

Every controller of an HA installation must use a wrapping key the installation
knows. The installation keeps a set of key canaries in the metadata store, one
per accepted key, each a random value sealed under that key; canaries are only
added, never rewrapped or replaced (except by a rebind, below), and the set
holds at most 32. A controller contends for execution leadership only when its
active key opens one of them. A controller whose key is refused does not
contend, logs `refusing execution leadership: wrapping key mismatch` with the
remediation, and reports the `metadata_store` readiness check `not_ready`
(`reason: wrapping_key_mismatch`); a wrapping key that is configured but cannot
be built (a malformed key, or more than one previous key) does the same with
`reason: wrapping_key_configuration_invalid`. Fix its key configuration and
restart it. The `wrapping_key` readiness details name the active and previous
key providers, never key material.

The key service may also refuse a controller's active key for good (Azure Key
Vault 403 or 404; AWS KMS `AccessDeniedException`, `DisabledException`,
`KMSInvalidStateException` or `NotFoundException`): the key is disabled, deleted
or pending deletion, or the controller's identity may not use it. That is not a
mismatch: it says nothing about which key the installation knows. The rules:

- Two checks keep a controller that is not leading from contending while its
  active key is refused: the start-up check, and the background recheck (which
  runs while a start-up check could not complete, or a previous key's canary
  is not recorded yet). The controller logs `refusing execution leadership: the
  key service refuses the active wrapping key` (at start-up) or `the
  installation refuses this controller's wrapping key` (in the recheck), reports
  `not_ready` (`reason: wrapping_key_refused`), and rechecks from every 30
  seconds backing off to every 4 minutes. It contends once a check succeeds. A
  refusal does not use up a requested rebind. (A refusal the recheck sees
  between two terms of the controller's own counts as one seen while leading,
  below.)
- A leading controller whose active key becomes refused keeps leading: the
  periodic check (below) or the background recheck reports `degraded` (`reason:
  wrapping_key_refused`), no mismatch is recorded, and no run is handed off. A
  takeover by that controller would hold the continue-policy runs. Such a
  refusal, seen by the background recheck while the controller leads (or
  after it ended a term of its own, while it knows of no other controller
  holding the lease since), blocks contention once another controller has held
  the lease. The controller decides that whenever it contends without leading,
  from the lease row's last owner: the database reports the owner the row
  named before an acquisition, in the same transaction, and after an attempt
  refused because the lease is held the controller reads the holder, within
  that attempt's time (also before any refusal is recorded, while the row's
  last known owner is the controller's own, so that a holder of its own, such
  as an ended term of its own whose release failed, keeps a refusal seen next
  a leading one). If the last owner is another controller (an earlier run of
  the same controller counts as one; after a restart no refusal is remembered
  and the start-up check decides), or an attempt of the controller's own
  whose predecessor it could not learn (a database error lost the answer of an
  attempt made while not leading; a lost answer to a leading controller's
  renewal is not counted), the refusal becomes the block above, and a lease
  just acquired is released unused. A leading controller's renewal that the
  database answers by taking the row over from another controller (its expiry
  in the database passed before the controller's local deadline) ends the term
  and counts as another controller's too, also when that answer is too late to
  use or the term ended meanwhile, and when a later renewal finds the row's
  generation moved on after an earlier renewal's answer was lost. Known
  limitation: when such a takeover's answer is lost and the term then ends
  without another successful renewal (for example a renewal outage past the
  local deadline), the takeover is not detected and the refusal stays a
  leading one, because a lost renewal answer cannot be told from an ordinary
  renewal outage, which is no loss. If the last owner is the controller's own
  term, it contends and leads again, readiness still degraded: ending a term of its own (releasing an idle term to recover load
  generators whose execution epoch lapsed, or an in-place term rotation that
  steps down because the database's answer to its commit was an error or came
  too late), a renewal outage past its local deadline, a failed recovery and
  the like are no loss while no other controller took the lease, however long
  ago the term ended and however many of its attempts failed since. An
  attempt that fails with a database error, or a holder read that fails or
  runs out of time, decides nothing; the next attempt, one renewal interval
  later (10 seconds by default), does.
- The periodic check never blocks contention: a follower whose active key
  becomes refused after it was verified keeps contending (blocking it could
  leave no leader if every controller's key were refused) and reports
  `degraded` (`reason: wrapping_key_refused`).
- A key the installation does not know (a mismatch) is different: a leading
  controller steps down, as described below.

Fix the key's state or the controller identity's permission to encrypt and
decrypt with it.

The first controller to start records the first canary, after trying its keys
on what the installation already sealed: what stored runs sealed (active runs'
adoption tokens first, at most 16 items), up to two wrapped data keys of each
other store the same key seals (at most 16 in all: encrypted project and
application secrets, unexpired protected-source sessions, business keys, run
and project live tables, and cluster and cloud connection credentials), and the
authoring receipt key. Each store is sampled from two windows of its rows, each
read through an index, never from a scan of the whole table, so the cost does
not grow with the installation: the last 64 rows in primary-key order (for
project secrets, the 64 most recently updated secrets of the last projects by
ID), and a walking window of the next 1024 rows in primary-key order, which
starts at the beginning of the store and, at every recheck by the same
controller, resumes after the last row the previous check read, starting over
once it reaches the end. Run live tables read their last 4 rows, and a walking
window of 256 rows on PostgreSQL or 16 on SQLite (of each row the database
keeps only the first 4 KiB of the seed metadata; on SQLite that still loads
each row's whole seed metadata, about 1 MiB at most, one row at a time), and
sessions only the 64 expiring last. Of the rows read, the newest that hold a
wrapped key are tried (by when the key was sealed: a secret's or connection's
last update, a business key's or live table's creation); a store whose windows
hold no wrapped key contributes nothing to that check. The sample is
deterministic: the same rows give the same sample at the same recheck, and a
controller's restart starts each walk over. Each store's read is bounded to 5
seconds. A check that fails (for example a key service outage while the
sampled keys are opened) does not move the walking windows on: the next check
samples the same rows. Only the wrapped data keys
are opened, never the values they seal, and the whole probe is bounded to a
minute (a probe that runs out of time is retried like a key service that cannot
be reached). Import artifacts
(files under the protected import root) and the AI agent and administrator
support credentials are not sampled. What a
run sealed is its adoption token, its sealed pinned secrets' key, and the tokens
and pinned-secret keys an evacuation journal in its record nests. It records
nothing and refuses to lead when every configured key refuses an active run's
token, or when none of the sealed data opens and something a run or a store
sealed (an active or ended run, a stored secret, session, business key, live
table or connection credential) refuses the keys, or an active run's token
cannot be opened by any of them for a reason of its own (the previous key that
sealed it is refused by its key service, or it lacks its KMS encryption context)
(`reason: wrapping_key_unverified_sealed_data`); any other item of that kind is
skipped. An installation that upgrades with only fail-policy run history (no
sealed adoption tokens) is therefore still judged by its stored secrets and
credentials: a replica with the wrong key that checks first is refused instead
of defining the installation's key. Either this controller has the
wrong key, or the data tried was sealed under a key the installation no longer
configures. The second happens without anything being wrong when an
installation with no canary yet rotated its key earlier and then dropped the old
key: items sealed once and never sealed again (a project's business key, a
cluster or cloud connection credential not edited since, a secret not changed
since) still need the old key, and if a check's sample holds only such items
nothing opens. Once a check has first found such data, the controller takes the
rest of the walk in progress at the walk's pace (the next step 50 milliseconds
later, each step with the walking windows further on), so when items sealed
under its key exist anywhere in a sampled store (a secret or connection
credential written since the rotation, a project, live table or session created
since), the walk reaches them and the key is accepted in minutes even in a large
store (1024 rows per store per step; for run live tables 256 on PostgreSQL, 16
on SQLite). Once that walk has read every store to its end without opening
anything, the controller rechecks every 30 seconds, one step per recheck (a
controller contending unverified, below, backs off from every 30 seconds to
every 4 minutes). A restart starts the walk over.

A key that opens nothing records the first canary only once the controller has
read every store to its end, since it started, with nothing sealed found: a
check whose windows happen to hold no sealed item proves nothing. Until then the
controller does not contend and reports `not_ready` (`reason:
wrapping_key_checking_sealed_data`; see the rolling-update note below), taking
the next step of the walk 50
milliseconds later (each step is one bounded read per store, so a store of N
rows takes about N/1024 steps; run live tables N/256 on PostgreSQL, N/16 on
SQLite). An installation with nothing sealed is read in one step, and its first
controller records its key at once. Once a check of a controller has found
sealed data, that controller records the first canary only with a key that
opens some of it: a later recheck whose windows happen to hold no sealed item
does not let a key that opened nothing through. It forgets that evidence only
when a later walk of every store finds none (for example after the unreadable
items were removed); a restart forgets it too, and walks again from the
beginning. What stored runs sealed and the authoring receipt key are tried at
the first step of a walk and at the step that completes it, not at the steps
between. A stored item whose opening fails the same way at three checks in a
row (an error of the key service other than a refused key or a failed
authentication, for example an Azure Key Vault `400` for that one envelope) is
skipped, with a warning, so the walk moves on; it counts as neither opened nor
evidence, and a walk that skipped one and opened nothing does not record the
canary: the check reports it as not verified and is treated like a key service
that cannot be reached (after 30 seconds the controller contends unverified,
`reason: wrapping_key_unverified`, and keeps checking in the background, without
recording the canary until a check opens something or a whole walk skips
nothing). A walk reads each store once in primary-key order, so a row sealed
while a walk goes on, behind the walk's position in its store, is found only by
a later walk; that needs a keyed controller sealing data without a canary,
which only a controller contending unverified does. When everything sealed
predates the rotation, no recheck opens anything: that data is already
unreadable with the configured keys; the check only reports it. If the old key
still exists, configure it as the previous key
(`APEXLOAD_WRAPPING_PREVIOUS_MASTER_KEY`,
`APEXLOAD_WRAPPING_PREVIOUS_KEY_VAULT_KEY_ID` or
`APEXLOAD_WRAPPING_PREVIOUS_KMS_KEY_ID`): the data opens again and the check
passes. If it is gone, a rebind (below) records the configured key as the
installation's key; it opens, re-seals and deletes nothing, so the old items stay
unreadable until they are re-entered (secrets, connection credentials) or
recreated. When some of the data opens, an
ended run's token, a stored item or any other item that refuses the key only
logs a warning.
Only an active run's own adoption token refuses a key on its own: it is sealed
again by every arm. Pinned secrets carried from an earlier arm and what an
evacuation journal nests (copies of an earlier arm's) are not, so they may predate a deliberate
key change and count like an ended run's token. A run that ends keeps no adoption
token (its continuity record is retired), only its sealed pinned secrets, so an
ended run is evidence through its token only in records written by a release
that did not retire them; such records are not rewritten on upgrade, nor by a
later edit of the finished run (a rename, a tag, a baseline pin: only a write of
a run's status retires its record), so a first check made after upgrading to a
release that retires them still finds those tokens. A run that ended on such a release (for example while a controller
contended unverified, before a first check completed) counts through its sealed
pinned secrets, and one that pinned no secrets counts for nothing. The authoring receipt
key alone never refuses a key, it only logs a warning: it is sealed once and
never again, so it predates any key change made since. With no sealed data at
all, the first controller's key defines the installation. The check proves that
a controller's key is one the installation accepted, not that it opens every
sealed item: data sealed under a key no controller has configured any more stays
unreadable.

A controller of an HA installation with no wrapping key configured opens nothing
sealed. It does not contend for execution leadership while the installation has
a key canary or, with none, sealed data (what a stored run sealed, or a wrapped
data key of a store above): it logs `refusing execution leadership: this
controller has no wrapping key` with the remediation and reports `not_ready`
(`reason: wrapping_key_missing`), rechecking every 30 seconds. Configure the
installation's key on it. With no canary, it walks every store before it
contends: each step reads the same windows as a keyed controller's check (the
last 64 rows of each store and the next 1024 in primary-key order; for run live
tables the last 4 and the next 256 on PostgreSQL or 16 on SQLite; for sessions
the 64 expiring last), the next step resuming where the previous one stopped,
and it contends only once every store has been read to its end with nothing
sealed found. The steps follow one another 50 milliseconds apart, each a
bounded read through an index, so an installation with large stores takes
longer to conclude (a store of N rows takes about N/1024 steps; run live tables
N/256 on PostgreSQL, N/16 on SQLite); meanwhile the controller reports
`not_ready` (`reason: wrapping_key_requirement_checking`). Nothing records the
conclusion: every start of a controller without a key walks again (a recorded
conclusion would hide sealed data written after it). What stored runs
sealed is counted at the first step and at the step that completes the walk.
One sealed item is enough, so a step stops at the first store whose windows
hold one; the controller then refuses, and its next check, 30 seconds later,
walks from the beginning again. A step that fails leaves the walk where it was.
A walk reads each store once in primary-key order, so a row sealed while it
goes on, behind its position in the store that ends last, is not found by it;
that needs a keyed controller sealing data with no canary recorded, which only
one contending unverified does, and its canary, once recorded, stops the
keyless controller (below). Configure the key on every controller of an installation that uses
one rather than relying on this check. Each step is bounded by the time each
store's read may take (5 seconds each, 45 seconds with the canary reads), so a
slow but working database completes it. When a step cannot complete (the database
does not answer in time) the controller does not contend: it fails closed,
retrying with a backoff of up to 10 seconds, and after 30 seconds of failures
logs `refusing execution leadership: this controller has no wrapping key and
could not check whether this installation uses one` and reports `not_ready`
(`reason: wrapping_key_requirement_unknown`) until a check completes. An
installation that never used a key is otherwise unaffected: its controllers
contend once their walk concludes, which takes one step when the stores are
small. So is a single-active controller (no `APEXLOAD_CONTROLLER_HA`), which makes no
wrapping key check at all. A controller without a key that contends keeps
checking every 30 seconds: once a keyed controller records a canary, it stops
contending (a leading one steps down). To run an HA installation without a key
on purpose (no controller without the key can open what the key sealed; the
rebind changes no sealed data), stop the other controllers and start one
without a key once with
`APEXLOAD_WRAPPING_KEY_REBIND=1`: the canaries are replaced by a keyless marker
that lets controllers without a key contend, until a keyed controller's first
check records a canary over it.

To rotate the wrapping key, roll out twice, on every controller:

1. Keep the old key active and set the new key as the previous key, in one of
   `APEXLOAD_WRAPPING_PREVIOUS_MASTER_KEY`,
   `APEXLOAD_WRAPPING_PREVIOUS_KEY_VAULT_KEY_ID` (for example the next version of
   a versioned Key Vault key) or `APEXLOAD_WRAPPING_PREVIOUS_KMS_KEY_ID`. At most
   one previous key may be configured: setting more than one is a configuration
   error (`reason: wrapping_key_configuration_invalid`). Each controller can then
   open what either key seals, and tries to record the new key's canary. Before
   step 2, check that the `metadata_store` readiness check of every controller is
   `ready`. While it is `degraded` the new key's canary may not be recorded:
   - `reason: wrapping_key_previous_unrecorded`: the new key could not seal it
     (for example a key-service permission not granted yet, or the store
     failed). The controller retries it, from every 30 seconds backing off to
     every 4 minutes; fix the cause and wait for the reason to clear.
   - `reason: wrapping_key_unverified`: the key service could not be reached
     when the controller started, so it contends without the check (below) and
     completes it, recording the canary, once the key service answers.
   - `reason: wrapping_key_canary_set_full`: the set is full. Reset it with a
     rebind (below) while the old key is active and the new key previous.
   - `reason: wrapping_key_rebind_set`: unset `APEXLOAD_WRAPPING_KEY_REBIND`
     first; the message names any other condition that also applies.
2. Make the new key active and set the old key as the previous key. New data is
   sealed with the new key; what the old key sealed still opens.

A controller still on the old key that restarts during the rollout is accepted.
A mistyped new key opens no canary in step 2 and is refused, while correctly
configured controllers are never locked out; a mistyped previous key in step 1
only adds a canary no key uses (one of the 32). There is no rewrap tool: keep the
old key configured as the previous key for as long as data it sealed exists.

A rebind replaces the canaries with one for the active key (and one for the
previous key, if configured): use it to clear a full set, or when the
installation's key was replaced on purpose and the old key is gone. A rebind
records keys only: it opens, re-seals and deletes no sealed data. What only a
key that is no longer configured opens was unreadable before the rebind and
stays so after it; keep the old key as the previous key instead if you still
have it. Stop the other controllers and start one with
`APEXLOAD_WRAPPING_KEY_REBIND=1`: the first check of that process that completes
applies it (a check that cannot reach the key service does not use it up).
Unset the variable afterwards; while it is set the controller warns and the
`metadata_store` readiness check is `degraded` (`reason:
wrapping_key_rebind_set`). A key service that cannot be reached is retried; after
30 seconds of such failures in a row the controller contends without the check,
but never once its key was refused. It then reports `degraded` (`reason:
wrapping_key_unverified`) and completes the check in the background. A rebind
requested for that start (`APEXLOAD_WRAPPING_KEY_REBIND=1`) that no check could
use yet is applied by the background check once the key service answers. A key
the installation does not know is then reported `not_ready` (`reason:
wrapping_key_mismatch`) and logged with the remediation (each distinct condition
is logged once); a controller that leads
at that moment steps down (at the next check if it acquired the term while the
refusal was being recorded) and does not contend again until a later background
check accepts its key. It marks its adoptable runs for hand-off, but that rarely
saves them: their key material (the runs it started, and the rotated tokens of
runs it adopted) is sealed with the refused key, which a successor can open only
if it has that key configured, for example as a previous key it could not record
a canary for because the set is full. Otherwise the successor holds them, and
they end `FAILED`, or `ABORTED` for an operator stop, once their generators
confirm they stopped.

The `metadata_store` check reports one reason. `not_ready` reasons, in order:
`wrapping_key_configuration_invalid`, `wrapping_key_unverified_sealed_data`,
`wrapping_key_refused`, `wrapping_key_missing`, `wrapping_key_requirement_unknown`,
`wrapping_key_mismatch`, then `wrapping_key_checking_sealed_data` or
`wrapping_key_requirement_checking` (a walk of the stores before contending, by
a controller with or without a key); while
`APEXLOAD_WRAPPING_KEY_REBIND` is set their message says so as well. `degraded`
reasons, in order: `wrapping_key_rebind_set`,
`wrapping_key_unverified`,
`wrapping_key_refused` (a refusal seen while contending or leading) or else
`wrapping_key_unreachable`, `wrapping_key_canary_set_full`,
`wrapping_key_previous_unrecorded`; the first that applies is the reason, and the
message names every one that applies. `wrapping_key_refused` is therefore
`not_ready` for a controller the start-up check or the background recheck keeps
from contending, and `degraded` for one that contends or leads (the periodic
check, or a recheck while leading).

**Rolling updates and the walk.** A `not_ready` answer is HTTP 503 on
`/api/v1/system/readiness`, the controllers' Kubernetes readiness probe in the
shipped manifests and Helm chart (liveness and the Helm startup probe use
`/api/v1/system/health`, which the walk does not affect). A controller that is
still walking the stores (`wrapping_key_checking_sealed_data` or
`wrapping_key_requirement_checking`) is therefore not Ready, and a rolling
update does not terminate the old controllers, the leader among them, until a
new one has finished its walk and contends. Every start of a controller without
a key walks again, and so does a keyed controller's first start on an
installation with no canary (for example when a key is first added to an
installation that ran without one), so on an installation with large stores a
rollout step can take minutes: raise the Deployment's `progressDeadlineSeconds`
(and any `helm --wait` timeout) above the walk's duration if a rollout is
reported as stalled. If every controller restarts at once, none is Ready, and
none leads, until the first walk completes.

Once a controller contends, it seals and opens a random value with its active key
every 5 minutes (two key-service calls). While that fails (the key service
stopped answering, a permission was removed, the key was disabled after
start-up), the check is repeated from every 30 seconds backing off to every 5
minutes and `metadata_store` is `degraded` (`reason: wrapping_key_refused` for a
refusal, `wrapping_key_unreachable` otherwise): a takeover by that controller
now would hold the continue-policy runs. It affects neither leadership nor
contention. The check sees only the active key; a previous key that stopped
working is not noticed until a takeover needs it.

During a takeover the new leader prepares every orphaned run (opens its key
material and records its adoption intent), one run per worker, up to 64 at a
time, within one 10-second preparation window, before it claims the generators;
the claims then have their own 15 seconds. Both fit, with the acquisition and a
margin, inside the generators' default 45-second adoption grace. Preparing a run
takes, one after another, one key-service call for its prior token, one per
pending adoption intent, one for its pinned-secret snapshot if it has one, one
per durable live table, and one to seal its successor token; on a key ring whose
active key does not open what a previous key sealed, each of those opens tries
both keys. With `c` calls a run at `l` seconds a call, and a key-service request
quota of `q` calls a second for the key (see your provider's documented
quotas: Azure Key Vault limits key operations per vault, AWS KMS limits
cryptographic requests per account and Region), a takeover prepares about
min(64 x floor(10 / (c x l)), 10 x q / c) runs; the others are held. Calls
beyond the quota are throttled; a throttle is retried, but the runs not
prepared by the end of the window are held all the same. What happens to each
run:

- A key-service call that fails transiently is retried for that run, waiting
  from 0.2 up to 1 second between attempts, until the window ends: a service
  that cannot be reached or does not answer (a black-holed egress hangs until
  the window ends), a throttle (HTTP 429, `ThrottlingException`), a server error
  (5xx), and a credential the service rejects or that cannot be obtained (an
  expired token or bad signature, Azure Key Vault 401, a missing workload
  identity). A metadata-store error while the run's live tables or rendezvous
  are listed, claimed or read, its project tables attached, or the project's
  live table policy or the run initiator's permission to write those tables
  read (a store restarting or failing over, a statement or connect timeout), is
  retried the same way and holds the run if it lasts the window; the store's
  answer about that state itself (missing, claimed by another term, closed,
  corrupt, over its recovery limit, changed under the restore, its project
  gone, live tables disabled for the domain, or the initiator no longer active
  or allowed) ends the run as before. A live table this controller cannot
  restore yet for a reason that ends on its own is retried the same way: a
  project table still served by this process's actor of an ended term (a term
  rotation in the same process; the calls waiting in that actor end at once,
  so it drains within a retry), being checkpointed for an idle release, or with
  an operation still in flight, and live table memory held for the moment by
  another in-flight recovery reservation (another run being prepared, or a
  project table, or a retained instance of one, being created or loaded, by an
  ordinary API call or the maintenance sweep as well as by another run's
  restore) or by a project table being released (checkpointed for an idle
  release), when the run's tables fit once those end. Memory held
  by this controller's running runs' live tables and its other loaded project
  tables is not freed within the window: a run whose tables do not fit beside
  them, even once the reservations and releases end, ends as before.
- A failure that retrying cannot change holds the run at once: its key material
  was sealed by another key (its key id names a key that is not configured, or
  the key rejects it), the ciphertext lacks its KMS encryption context, or the
  key service refuses the key, either the active key or a previous key that
  sealed the run (Azure Key Vault 403 or 404; AWS KMS `DisabledException`,
  `KMSInvalidStateException`, `AccessDeniedException` or `NotFoundException`).
- A run still not prepared when the window ends, including one whose turn never
  came, is held.
- A held run is offered to no generator, so the claims fence it, and it stays
  `STOPPING` until its generators confirm its work stopped (or an administrator
  attests it); it then ends `FAILED`, or `ABORTED` for an operator stop. When the
  hold itself cannot be written (the metadata store failed), it is retried in
  the background while that leader's term lasts and until shutdown; meanwhile
  the run shows `RUNNING` with no runtime, and a later takeover pass of the same
  term leaves it to that hold (the hold is never written over a run that has a
  runtime). An operator stop or CI abort of such a run writes the hold at once,
  as a stopping run, with the stop's actor. An operator stop then ends it
  `ABORTED`, except that a run whose outcome was already decided `FAILED` keeps
  `FAILED`; a CI abort records its reason and ends it `ABORTED`. A run still
  under its evacuation journal is held as an interrupted evacuation instead: a
  stop or CI abort writes that hold at once with the stop's actor and, as for an
  already-held run, changes nothing else (the hold's reason is kept, a CI
  abort's reason is not recorded, and the attestation or the generators' proof
  decides the outcome). If that write fails too, or another write of the hold
  is in progress at that moment (any of them: the takeover pass's first write
  as well as a background retry), the stop answers `503` with `Retry-After`;
  the stop's actor is written with the hold either way, by the write in
  progress or by the background retry (once the store answers), and retrying
  the stop is safe. A stop that arrives
  once the retry can no longer write the hold (its term ended, or the
  controller is shutting down) takes the ordinary stop path.
- A stop, abort or CI abort of a run that is already held (as interrupted, or
  as an interrupted evacuation) answers successfully and changes nothing but
  who stopped it, if no one was recorded yet: no stop reaches the generators,
  and the held reason, with its decided outcome, is kept. If recording who
  stopped it fails, the request answers `503` with `Retry-After`; nothing else
  changed. These `503` answers carry the code `run_stop_record_retry` and a
  `ref`; the store's error is in the controller log under that ref, not in the
  answer. A stop or abort that reaches a replica that is not the execution
  leader answers `503` with code `not_execution_leader` and `Retry-After: 1`;
  retry it against the leader. A CI abort that fails for
  any other reason answers `409`.

The runs that were prepared are claimed, and recovery completes: a key-service
fault never keeps admission closed, and the takeover is neither retried nor
handed to another controller for runs that could not be prepared.

Known limitation: a key-service fault on the new leader holds every
continue-policy run it affects, and those runs end `FAILED` (or `ABORTED` for an
operator stop), even when the fault is only that controller's (a missing
workload identity, a black-holed egress, a key permission granted to the other
controllers' identity but not to this one), or when the key service is merely
slower than the capacity above allows. Another controller does not take them
over automatically. A controller whose identity alone may not use a previous key
is still accepted (its active key opens a canary), reports `metadata_store`
`degraded` with `reason: wrapping_key_previous_unrecorded` because it cannot
check that key, and holds the runs sealed under it at a takeover. Before
failovers and rollouts, make sure every controller can reach and use the
wrapping keys, and that no controller's `metadata_store` readiness check reports
a `wrapping_key_*` reason. Readiness covers the active key continuously (the
periodic check above) and a previous key only at start-up and while its canary
is being recorded; the key-service latency is not checked.

Inspect `/api/v1/system/execution-readiness` for recovery/admission state and the
run's continuity history for adopted generations and observation gaps. Every
replica's answer also names the lease as the lease store records it, under
`execution_lease`: `state` (`held`; `expired` once the last holder's term
ended or lapsed and no controller holds it yet; `absent` when no controller
ever held it; `unavailable` when the lease store could not be read),
`generation` (the term) and `observed_at` for every caller; and, for an
authenticated caller only, `holder` (the controller identity:
`APEXLOAD_CONTROLLER_ID`, or the host name and an instance ID; never the owner
token that fences its writes), `holder_is_self`, `acquired_at` and
`expires_at`. Give every replica its own `APEXLOAD_CONTROLLER_ID`, or leave it
unset, so the holder names one controller. The route itself stays
unauthenticated, as the ingress, load-balancer and EndpointSlice checks need:
an anonymous caller, or one whose credential (API key, session or
trusted-proxy identity) does not authenticate, gets the same status and the
lease's `state` and `generation` but no controller identity or term times;
send the credentials you use for the API (for example
`Authorization: Bearer <api key>`) to see the holder. With authentication off
(`dev` or `disabled` mode) every caller counts as authenticated, as on every
other route. `execution_leader` is computed live for each answer, while
`execution_lease` comes from the shared read below and can be up to a second
old: for about a second after a takeover or a step-down the two can disagree
(a new leader can answer `execution_leader: true` with `state` `expired` and
the previous holder's identity and generation, and a replica that just stepped
down can answer `false` while `execution_lease` still shows itself holding).
Read the pair again after a second before acting on a mismatch. The lease row is read at most once a second,
with a 500 ms bound, and the read never changes the readiness status: a
follower answering while the leader recovers, or while the lease store is
unreachable, answers exactly as before with `state` `unavailable` in the
second case. The same values are exported as `apexload_execution_leader`,
`apexload_execution_lease_observed`, `apexload_execution_lease_generation` and
`apexload_execution_lease_holder` (see [Observability integrations](OBSERVABILITY_INTEGRATIONS.md)),
whose `holder` label names the controller identity to any scraper:
`GET /metrics` is not behind the API's authentication, so protect it with
`APEXLOAD_METRICS_TOKEN` and/or a dedicated `APEXLOAD_METRICS_ADDR` listener
restricted by NetworkPolicy. Missing
observations remain gaps, not zero load. Autonomous generator-driven phases
(`ramp_up`, `target_duration`, `ramp_down`, pre/post resource baselines, and
duration completion) continue through the orphan gap, whereas controller-driven
shapes (stage schedules, traffic profiles, goal-oriented TPS, and sustained-P99
auto-stop) hold their last target during the gap and jump to the current schedule
position upon adoption (or finalize `COMPLETE` if the run duration elapsed during
the gap). Verify terminal archive completeness; partial or missing generator
evidence cannot become a complete result merely because execution reached a
terminal status.

Each failover record's unobserved gap (`last_observed_at` to `adopted_at`,
`gap_seconds`) starts at the latest moment a controller is known, from the
store, to have observed the run: normally the newest live-metrics sample the
lost leader persisted, so the gap is at most one metrics tick longer than the
outage. When the store has no newer observation it starts at the previous
failover's adoption (a leader lost before its first sample), then at the run's
start. The successor reads the history within the adoption pass, for at most
2 s; when the read fails or times out, the gap starts at the latest of the
previous failover's adoption and the checkpoint's arming time instead, an
estimate the controller logs ("its failover gap is an estimate"). A leader lost after the load finished (while it collected archives) has
its last sample at the end of the load, so the gap includes the archive
collection time. Both ends are read from different controllers' clocks: a
lost leader whose clock ran ahead records a gap of `0.0 s`, never a negative
one. Every adoption records a gap; a record with none (`n/a` in the report,
"Not recorded" in the dashboard) was written by an older release.

A run that ends keeps, in `tests.continuity_checkpoint_json`, only what a
finished run still needs: its failover history (report, API, comparisons),
its participant targets (an archive collection retry still pending reads
them), and the sealed pinned secrets (a support bundle's redaction opens
them). The sealed run-supervision token, the adoption intents and the
per-generator stop proofs are dropped in the transaction that writes the
run's terminal status, whichever write it is (a status transition or a full
save, such as a run aborted while it was still initializing); its telemetry
recovery checkpoint is dropped there too. A failed-closed evacuation journal
left in the column keeps its topology, fenced source and failover history;
the checkpoints it nests lose their sealed tokens, adoption intents and stop
proofs. Rows of runs that ended before this release are not rewritten.

A run aborted by a controller, for example a fail-policy run that a
gracefully stopped leader stops on a rolling restart, sends a `test_aborted`
notification. Subscribe webhooks to `test_aborted` (Settings → Integrations →
Notifications) to be told; its `aborted_by` condition is `user`,
`controller_shutdown`, `controller_failover` or `controller`. Webhooks with
no event filter already receive it. The origin is held in the memory of the
controller that ends the run: a lost leader's shutdown stop that a successor
finishes is reported as `controller_failover`, and a stop recorded with an
operator (`stopped_by`) as `user` on any controller. A run a plan's Stop
plan ends before it started is reported as `user` when a user stopped the
plan, `controller` otherwise. When a shutting-down controller closes its
notification dispatcher, it admits no new deliveries but waits for the ones
already admitted (such as the `test_aborted` of a run its stop pass ended),
retries included, for up to 10 seconds of its 30-second shutdown deadline
(inside the Deployments' 45-second `terminationGracePeriodSeconds`), keeping 2
seconds for the rest of the teardown. A delivery still in flight then is
cancelled; the controller logs `notification deliveries cancelled at the
shutdown deadline` with the number cancelled.

`scripts/ha-failover-harness.sh` waits on `/api/v1/system/health` for each
controller before it starts the run.

The archived HA design record (`docs/archive/plans/HA_RUN_CONTINUITY_2026-10-19.md`)
preserves historical decisions, protocol details, and measured controller-failover
results. Follow the [node storage recovery procedure](ARCHIVE_SOURCE_RETENTION.md#node-storage-recovery)
for worker and volume state restoration. Combined controller/generator loss and
production multi-node qualification remain tracked in the
[node-failure readiness ledger](NODE_FAILURE_READINESS_PLAN.md); controller-only
adoption and same-host trials do not close external cloud node-loss gates.

### Resolving an unproven generator evacuation

A canceled evacuation can stay `STOPPING` when a restarted replacement rejects
the old generation and cannot acknowledge an exact-generation stop. For the
current controller's canceled run with a durable evacuation journal, automatic
cleanup makes one initial round and at most five retry rounds. Each participant
RPC retains its existing bounded timeout and retry count. Exhaustion records
`automatic evacuation stop retries exhausted` durably before the worker retires.
A failed diagnostic write remains retryable without sending more stop rounds.

Three opt-in controller flags extend successor reconciliation across earlier
evacuation journal phases (verified in local in-process and fault-harness tests;
not yet qualified on a multi-node cloud cluster):

- `APEXLOAD_EVACUATION_ROLLBACK_RECOVERY=true`: enables version 4 evacuation journals so a successor controller rolls back an interrupted `prepared` or `staged` evacuation to its prior topology and releases pending replacement capacity. The rolled-back replacement also leaves the run's archive collection sources, so the run's archive does not require it (as for a clean rollback by the evacuating controller; see [rolled-back evacuation candidates](ARCHIVE_SOURCE_RETENTION.md#rolled-back-evacuation-candidates)). If the evacuating controller cannot write that retraction, it keeps the `prepared` or `staged` journal instead of restoring it, so a successor can roll back again; until a later evacuation retries the retraction and restores it, the run starts no new evacuation. A run whose archive stage still could not retract a candidate fails with an error naming rolled-back evacuation candidates that are still required archive sources.
- `APEXLOAD_EVACUATION_ROLLFORWARD_RECOVERY=true` (with rollback recovery enabled): enables version 5 journals recording the replacement's staged duration and a `replacement_committing` mark before `CommitWork`, allowing a successor to adopt surviving shards plus a committed replacement, commit replacement capacity, and then clear the journal (holding the run `STOPPING` if commit proof is absent).
- `APEXLOAD_EVACUATION_REPLACEMENT_RESTART=true` (with rollback and roll-forward enabled): enables version 6 journals so that when a source was fenced for an eligible stateless-HTTP workload whose replacement never committed (or was not adopted) and the old replacement's acknowledged epoch claim proves it runs nothing of the run, the successor restarts the moved share on another eligible load generator bounded by its journaled duration.

The run remains `STOPPING`; its possible participants and capacity stay held.
The run error preserves the original cause, unresolved stop errors and the
resolution action. A canceled controller context, expired lease, missing
heartbeat, Kubernetes `NotReady` state or reused pod name is not proof that a
process stopped. Do not erase epochs or change the global owner generation to
force cleanup.

A system administrator may use
`POST /api/v1/tests/{id}/interrupted-stop/resolve` only after independently
establishing that **every generator process that could execute the run is stopped
or fenced**, including staged replacements and old process incarnations. Send
`{"attestation":"all-generator-processes-stopped","note":"<operator evidence>"}`.
The route is audited. A missing attestation is rejected; an active runtime or an
already resolved run is ineligible. Transient persistence/ownership failure
returns an error and must not be treated as successful resolution.

A successful resolution first persists `FAILED` and the explicit proof while
preserving the cause. Cleanup then closes retained transports and reconciles
archive failure and capacity. Missing archive evidence stays incomplete;
capacity that lacks its own safe-release proof stays quarantined. The operation
does not create a successful result, advance the execution epoch or delete
retained source evidence. Successor recovery continues to use its existing
all-participant process-fence protocol. Terminal/stale-runtime cleanup and runs
without an eligible evacuation journal retain their existing cleanup contracts.

The same-leader intervention review records the local failure, persistence and
authorization regressions. Deployed
multi-host failure qualification remains pending. Historical successor proof
wording remains readable. Older controllers do not recognize the new same-leader
proof for post-terminal cleanup; retain the record and upgrade the cleanup owner
instead of erasing its journal or inventing another acknowledgement.

### Restart Contracts

| Condition | Expected behavior |
| --- | --- |
| Controller restarts with queued tests | Reload queued tests and continue capacity/start reconciliation |
| Controller restarts during local run | The successor claims the new execution term and marks an unresolved in-process run failed; a committed terminal manifest can be recovered through the archive outbox |
| Controller restarts during distributed run | Default `fail` policy stops stale work and fails unresolved runs without replaying the start. An armed `continue` run can be adopted within its grace; failed adoption must reconcile stopped work. Retained terminal artifacts remain eligible for archive recovery |
| Scheduler restarts | Evaluate persisted `next_run_at` values and materialize due schedules once |
| Archive writer restarts mid-run | Preserve partial files for diagnosis; final manifest is written only after successful finalize |
| Dashboard static assets missing | API remains available; `platform_integrations.dashboard_static_assets` reports `degraded` on `GET /api/v1/system/readiness` |

### Production Readiness Surface

`GET /api/v1/system/readiness` returns a machine-readable readiness response (see [Readiness Gate](#readiness-gate) for the expected production check states). Overall status is `ready`, `degraded`, or `not_ready`; `not_ready` returns HTTP 503 so Kubernetes readiness probes can hold traffic away from an unsafe controller.

The dashboard renders this payload in **Monitoring** (`#/monitoring?category=overview`), including the aggregate state, per-check state, messages, and detail fields. Use this surface before release windows or controller maintenance to confirm the backend readiness probe matches what platform users will see.

### Upgrade And Migration Policy

SQLite remains suitable for local development and single-node evaluation. PostgreSQL is the production target for shared enterprise deployments because controller replicas and singleton leases need shared transactional coordination.

Archive bundles carry schema versions in both metadata and manifest files. Readers should preserve backwards compatibility for supported archive schema versions and expose report-completeness warnings for missing optional files.

Dashboard static assets are versioned with the controller binary. Production rollout should build the dashboard before packaging the controller and verify that root SPA routing serves `index.html`.

Metadata schema (fresh baseline): this release starts from a new database
schema, recorded as version 100 (`baseline`) in `schema_migrations` with a
per-dialect fingerprint. It creates its schema only in an empty database and
does not upgrade a database an earlier build created. Building the baseline
in an empty PostgreSQL schema is one transaction of about 930 statements, one
round trip each: on a high-latency database the first start can take
minutes. A liveness kill part way rolls the build back, and the next start
begins it again, so the pod could crash-loop: the Helm chart's controller
therefore has a startup probe (`controller.startupProbe`, 10 s × 180 = 30
minutes by default) that holds liveness off until the first answer; raise
`failureThreshold` for a slower database. At startup,
before any DDL, the controller decides:

- **Empty database** (no tables with names APEX Load uses, and no object of
  another application with a name the baseline gives one of its own indexes,
  triggers, sequences, types or functions; on PostgreSQL, in the schema the
  first entry of `search_path` names): it builds the whole schema in one
  transaction, creating every object without `IF NOT EXISTS`, checks every
  named index and trigger is on its table, and records the baseline row. A
  failure leaves the database empty. Replicas starting together build it once.
- **At the baseline** (the version 100 row is present, its fingerprint
  matches this build and every baseline table exists): no DDL runs, except
  the opt-in TimescaleDB setup (`APEXLOAD_TIMESCALEDB`). Tracking triggers
  that are missing, disabled or set to fire only on replicas, named indexes
  and triggers missing or on another table, and scripts without a content
  revision are logged as warnings (`the database schema differs from this
  build's schema`, then one `schema drift` line per difference) and listed as
  `drift` in the schema status and on the database page, and so is an
  `insert_seq` column dropped by hand, left without its default, or whose
  sequence was dropped (none is re-added; see **Schema drift and repair
  mode** below for what `APEXLOAD_SCHEMA_REPAIR=1` re-creates); they never
  stop the start. On PostgreSQL the trigger functions
  are checked too: one whose body or `search_path` is not the baseline's for
  this schema is refused (`trigger_functions_changed`, below), because
  writes would then bump no counter, or another schema's. Repairs of rows the
  start makes on every start are skipped with a warning when the database or
  the login may only read, so a read-only SQLite file or a read-only
  login still opens; a login that may not read every baseline table (SELECT on
  the table, or on each of its columns) fails the start (`may not read N
  tables`), and so does a login that may insert into `audit_events` or
  `object_activity_events` (INSERT on the table or any of its columns,
  directly, through a role or through PUBLIC) but has neither USAGE nor
  UPDATE on that table's sequence (`audit_events_insert_seq`,
  `object_activity_events_insert_seq`), without which every such insert
  fails (`has no USAGE on the sequence ...`, naming each one missing). A
  login that is not the schema's owner needs USAGE on the schema; SELECT,
  INSERT, UPDATE and DELETE on every table (SELECT alone for a read-only
  controller); and USAGE (or UPDATE) on both sequences, for example `GRANT USAGE ON SCHEMA apexload TO app;
  GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA apexload TO
  app; GRANT USAGE ON SEQUENCE apexload.audit_events_insert_seq,
  apexload.object_activity_events_insert_seq TO app;`.
- **Anything else is refused** and nothing in the database is changed. The
  start fails with `database refused (<cause>): <where> cannot be opened by
  this build: <what was found>. <what was left unchanged> <what to do>`, for
  example `database refused (pre_baseline): this SQLite database cannot be
  opened by this build: ...`. What was left unchanged reads `Nothing in it
  was changed.` for PostgreSQL; for a SQLite database in WAL mode `Nothing
  in it was changed: the database file and its -wal are left unchanged; a
  -shm index file may be created.`; and for one in a rollback journal mode
  `Nothing in it was changed: the database file and its -journal are left
  unchanged.` The controller and the desktop app log `database refused` with
  the `cause`, `where`, `detail`, `remedy` and `start_fresh` fields. The
  message never suggests deleting the old database.

A SQLite file is inspected in place before the store's own pragmas run,
through the target of a symbolic link, by a read-only connection. A
rollback-journal file is read read-only, creating no file: the database file
and its -journal are left unchanged. For a WAL file, the database file and
its -wal are left unchanged; a -shm index file may be created. A WAL file with a `-wal`
(it was not closed cleanly, or another process has it open) is read with
`mode=ro` and its real `-shm`, which SQLite may create or update and the
controller never removes; a WAL file without a `-wal` is read with
`immutable=1`, which creates no sidecar. In a directory the controller may
not write, a WAL file without a `-wal` (closed cleanly) is inspected and, at
the baseline, opened read-only that way, whether the file itself is writable
or not and whether a `-shm` is left over or not; one with a `-wal` is refused
as `cannot_inspect` (`read-only directory`, with SQLite's own error). A busy
read (another connection holds a lock it needs) is retried for up to 10
seconds. A page that does not parse is read again only while another process
shows signs of writing the database (the database file or its `-wal` changed
size or modification time, or, checked on Unix, another process holds a
writer's lock: the `-shm`'s WRITE or CHECKPOINT byte in WAL mode, the
database file's RESERVED or PENDING byte in a rollback journal mode), within
the same 10 seconds; otherwise the file is damaged and is refused at once as
`corrupt`. A process that only has the database open (an idle `sqlite3`
shell, a backup tool, another controller) is no such sign, so a damaged
database it holds open is still refused as `corrupt` at once. A database that stays busy or
keeps changing past the deadline fails the start with SQLite's error and
`start again`, which is not a refusal and offers no Start fresh. A refusal
is confirmed by a second inspection before it is reported. A damaged
rollback-journal file is refused as `corrupt` too, and so is a file that
starts with the SQLite header but whose header is damaged (a page size or
payload fractions SQLite rejects: `file is not a database`); a file without
the SQLite header keeps the driver's own error. A header naming a file
format version above 2 is `corrupt` too (no SQLite release writes one; a
future format would change the header string), and so is a schema format
number above 4 (header bytes 44 to 47); with a `-journal` beside a
rollback-journal file the header is judged after the hot-journal decision
(SQLite rolls a hot journal back before it reads the header, so a page 1
torn mid-write is judged on the rolled-back copy). The file is inspected as
a WAL database when the header's read version (byte 19) says WAL or a
`-wal` exists (SQLite opens one that exists, and creates a `-shm` for it).
Whenever a `schema_migrations` table can be read, a version newer than this
build's decides first: `newer_build`, whatever else a newer build changed (a
table it turned into a view, a view under a retired table name). A schema SQLite
cannot parse (`malformed database schema`, whatever follows: a syntax error,
an unknown table option, datatype, function or collation, a statement naming
a missing table or column, an invalid root page) is read again, still
read-only, with the statements that do not parse skipped, and its ledger
decides (that read drops the `_pragma` parameters of `APEXLOAD_DB` but
`busy_timeout`: the driver runs them in sorted order, and one that needs the
schema, such as `cache_size`, would run before it): newer than this build is
`newer_build` (no Start fresh: open it with the build that wrote it); a ledger this build knows (its own baseline, a
pre-baseline one, a different draft of the baseline, a baseline missing
tables) is `corrupt`, with Start fresh and the backup advice (at the baseline
the detail says the database holds an object this build cannot parse: damage,
or an index or view a newer SQLite added); no APEX Load tables at all is
`foreign_objects`; and only when the ledger cannot be read either (that read
fails, or the ledger table's own statement does not parse: never a foreign
ledger) is it `corrupt` when that read fails on a damaged page, for an
invalid root page or an orphan index, or when the ledger table's stored
statement is plainly damaged (not `CREATE ... TABLE schema_migrations`), and
`cannot_inspect` (`unparsable_schema`) otherwise, with no Start fresh: a
newer build most likely wrote it; open it with that build, or restore a
backup. A
rollback-journal file with a hot journal is refused as `hot_journal` when it
is read-only, or when `APEXLOAD_DB` opens it read-only (`mode=ro`; when
both hold, the refusal names the read-only file and mentions `mode=ro`); a
writable one is decided on a copy of it and its `-journal` in
a private `.apexload-inspect-*` directory beside it, and opened normally
(which rolls the journal back) unless it would be refused anyway. The start
holds that directory's `owner.lock` while it copies and checks (an exclusive
lock on Unix, an open handle on Windows) and removes the directory when it
is done. Before the copy, inspection directories a stopped start left (no
start holds their `owner.lock` and it is more than 10 seconds old, or dated
more than a minute in the future; or, without an owner file, the directory
is older than a minute or dated more than an hour in the future) are
removed, and the free space beside the
database is checked (the database plus twice its `-journal`: the copies,
and the copy's rollback, which can write the journal's pages back past the
end of the copied file): when there is too little the start is refused as
`hot_journal` with `not enough free space beside the database to check it
safely (needs N bytes, M free)`, and when the copy cannot be made for
another reason (a read-only folder, say) with `a copy to check it safely
could not be made beside it` and the copy's error; a copy that was made but
could not be read is refused with SQLite's error. The database file and its
`-journal` are stamped before and after the copy (size, modification time,
the file's identity: inode and device on Unix, volume and file index on
Windows, and on Unix the change time): a `-journal` that disappears while it
is copied, or either file changing or being replaced, even with the same
size within one timestamp tick (another program rolled the journal back and
wrote meanwhile), makes the start check the database again, up to three
times. A refusal decided on a copy is reported only when a second,
independent copy gives the same cause; otherwise the check starts again.
`mode=ro` in `APEXLOAD_DB` opens the database read-only.

| Cause | What was found | What to do |
| --- | --- | --- |
| `pre_baseline` | A ledger from a build before the new schema (versions up to 98) | Start this build on a new, empty database or PostgreSQL schema. Keep the old database and the old build if you need its data |
| `tables_without_ledger` | Tables with names APEX Load uses, but no `schema_migrations` | Use a new, empty database or schema |
| `foreign_objects` | A view, index or other non-table object with a name APEX Load uses for a table, or, in a database with none of its tables, an index, trigger, sequence, type or function of another application with a name the baseline gives its own (tables renamed aside in the same schema leave their indexes behind under those names) | Use a new, empty database or schema |
| `foreign_ledger` | A `schema_migrations` table another tool created, or one recording versions no APEX Load build wrote (such as 0 or 99) or this build does not know | Use a database or schema of its own |
| `incomplete_baseline` | The ledger records the baseline, but baseline tables are missing | Restore the database from a backup, or start on a new, empty database |
| `hot_journal` | SQLite only: a rollback-journal file whose `-journal` holds a transaction the program that last wrote it did not finish, when the file is read-only, `APEXLOAD_DB` opens it read-only (`mode=ro`), there is not enough free space beside it for the copy that checks it, or that copy cannot be made or read (a writable one is otherwise rolled back unless it would be refused for another cause) | For a read-only file: make it writable. For `mode=ro`: remove it for one start. For free space: free the space the message names. For a copy that could not be made: make the folder writable. Or let that program recover it, or open it with the `sqlite3` shell as a user who may write it, which rolls the journal back; keep the `-journal` file next to the database |
| `cannot_inspect` | SQLite only: a WAL file with a `-wal` in a directory the controller may not write (`read-only directory`: SQLite cannot create or use the `-shm` it needs to read the `-wal`), or one SQLite could not read read-only for another reason (`could not read it read-only`, with SQLite's error), or a schema this build cannot parse whose ledger cannot be read either (`unparsable_schema`) | Make the directory writable, or open the database once with the program that wrote it (or `sqlite3`) so it closes cleanly; for SQLite's own error, fix what it names; then start again. For `unparsable_schema`: a newer build most likely wrote it; open it with that build, or restore a backup (reopening it changes nothing) |
| `corrupt` | SQLite only: a page of the database file does not parse and no other process was changing it (`the database file is damaged`, with SQLite's error) | Restore it from a backup, or keep the file for SQLite's `.recover` command (`sqlite3 <file> .recover`), and start on a new, empty database; in the desktop app Start fresh moves it aside |
| `fingerprint_mismatch` | A baseline row from a different draft of the baseline (a development or pre-release build from before the baseline was sealed), or an applied migration from a different draft of that migration | Start on a new, empty database |
| `newer_build` | A ledger version above this build's | Run the build that created it, or a newer one |
| `missing_schema` | PostgreSQL only: the first schema `search_path` names does not exist (a `"$user"` entry without such a schema is skipped, as PostgreSQL does), or it names none | Create the schema, or fix `search_path` in `APEXLOAD_DATABASE_URL` |
| `schema_not_usable` | PostgreSQL only: that schema exists, but the login has no `USAGE` privilege on it; or the first entry is a system schema (`pg_catalog`, any `pg_*`, `information_schema`) | Grant `USAGE` (and `CREATE` for the first start), or fix `search_path` |
| `trigger_functions_changed` | PostgreSQL only: a revision-tracking function's body or `search_path` is not the baseline's for this schema (the schema was renamed after its build, or a function replaced or repointed), or the function is missing | After a rename, run the statements the message prints, exactly as printed: `ALTER FUNCTION "<schema>".<function>() SET search_path = "<schema>", pg_temp;` for each function, the schema quoted as an identifier; a replaced body needs a restore or a new schema; a missing function: start once with `APEXLOAD_SCHEMA_REPAIR=1` |
| `pending_migrations_read_only` | The database is this build's baseline with schema migrations still to apply, but the controller may not change it: a read-only file or folder, `mode=ro` in `APEXLOAD_DB`, a PostgreSQL login that may only read, a read-only session or a standby. Nothing was applied (a login that writes rows but does not own the schema gets an error naming the missing privilege instead) | Start once where the controller may write (a login that owns the schema, on the primary); later starts may be read-only again. No Start fresh |

**Schema migrations after the baseline.** The baseline is sealed: it never changes again, and
every later schema change ships as a numbered migration (version 101 onwards), so a release
upgrades a database at the baseline, or at an earlier release's migrations, in place. A database
whose ledger is the baseline (version 100) followed by some of this build's migrations, in order
and with no gap, is migrated on start, never refused: each pending migration runs in a
transaction of its own under the database's write lock (its statements, as written, then its
data step, then its ledger row), on PostgreSQL under the initialization lock, so replicas that
start together migrate once. A migration that fails is rolled back, the ledger is left as it was,
and the start fails naming the migration and the failing statement. A store that may not write
(a read-only SQLite file or open, a PostgreSQL standby, read-only session or a login that may
only read) is refused as `pending_migrations_read_only` before anything is tried; a login that
writes rows but may not change the schema (not the owner) fails the start naming the missing
privilege. Any other ledger (a newer version, an applied migration whose name differs, a gap,
rows without a name or fingerprint, another tool's ledger) is refused as above; an applied
migration whose fingerprint differs (another draft of it) is `fingerprint_mismatch`. Hardening
for changing an installed database (SQLite table rebuilds, retiring objects, statement-level
validation, migration-declared triggers, functions and online indexes) is added with the first
real migration.

**Schema drift and repair mode.** Every start compares the live schema with this build's golden
catalog (`pkg/storage/testdata/schema-head.<dialect>.json`) and runs the revision-tracking
checks; differences are logged and listed as `drift` in the schema status and on the database
page, with the time this controller checked (each replica checks at its own start), and never
stop the start. `APEXLOAD_SCHEMA_REPAIR=1` makes one start re-create the missing indexes (on
PostgreSQL through the online builder), triggers and PostgreSQL trigger functions of the
baseline, each on its own so one that cannot be made does not undo the others; everything else is reported only. Repair checks
each object exists where it is declared afterwards (an `IF NOT EXISTS` statement does nothing
when the name is taken elsewhere): one that does not is reported with the reason, not as
re-created. An index the online builder fails to build stays in the drift with the error. An object this
controller may not create (a read-only database, a standby or read-only session, no `CREATE` on
the schema, a table the login does not own or may not add triggers to) is reported with the
reason and is not marked repairable. A PostgreSQL revision-tracking function that is missing is
refused (`trigger_functions_changed`) unless the start runs in repair mode and re-creates it
with all its triggers; if repair mode cannot, the start is refused after all, except for a login
that may not write rows. The schema status lists as pending indexes only the builder's work:
indexes it was given (repair mode), builds in progress
(any role's `CREATE INDEX` or `REINDEX`, from `pg_stat_progress_create_index` and the lock it
holds on the table; ordinary readers, `ANALYZE` and autovacuum are not builds) and non-unique
declared indexes left invalid by a failed build. A missing index nothing will build, and an invalid `UNIQUE` index (never dropped
and rebuilt automatically: fix the duplicates, then `REINDEX INDEX CONCURRENTLY` it), are drift.
Column collations, PostgreSQL full column types, foreign key `ON UPDATE`, deferral and validity,
index access methods and operator classes, and `UNLOGGED` tables are compared; on a TimescaleDB
hypertable (found from `timescaledb_information.dimensions` whatever `APEXLOAD_TIMESCALEDB` says,
which also covers TimescaleDB 2.23 and later, which add no `ts_insert_blocker` trigger) only
TimescaleDB's own time and space indexes, its trigger, and the `NOT NULL` it sets on the time
column are excused. The online builder changes an index on such a hypertable without
`CONCURRENTLY`.

On PostgreSQL the start logs the schema it selected (`PostgreSQL schema
selected`). It reads `search_path` as PostgreSQL does (unquoted names have
their ASCII letters folded to lower case, names are truncated to 63 bytes, a
`"$user"` entry without a usable schema is skipped). PostgreSQL itself skips
any entry that does not exist or that the login may not use, and would
resolve names in the next one; the start refuses instead, so it never builds
in, or reads, a schema the operator did not name first. The build keeps the
configured path after the target schema (event triggers and extension
functions of other applications resolve as before), and pins each trigger
function's `search_path` to exactly its own schema, then `pg_temp`, so a
write to a schema's tables from a session of another schema advances that
schema's own counters. A fresh build also checks every index name it made
against the baseline's (an index of another application named like one
PostgreSQL derives for a baseline unique constraint is refused before the
build).

A PostgreSQL schema whose revision-tracking functions are only
missing (nothing renamed or replaced) is refused with repair mode as the
whole remedy.

In the desktop app the startup screen explains the refusal and offers
**Start fresh** only for the private SQLite database in the app data folder,
when it is a regular file, and the cause is one a new database answers. There
is no button, and the message says why or what to do instead, for
`newer_build`, `pending_migrations_read_only` (saying which updates wait and
what to make writable, or, on PostgreSQL, which login to start once with),
`hot_journal` (saying whether a read-only file, a read-only
open, free space, or a copy that could not be made or read stopped the
check), `cannot_inspect` (saying whether the folder is read-only, SQLite
could not read the file read-only, or a newer build most likely wrote a
schema this build cannot parse, `unparsable_schema`), the PostgreSQL causes (`missing_schema`, `schema_not_usable`,
`trigger_functions_changed`), a database outside the app data folder
(`APEXLOAD_DB`), a PostgreSQL store (the screen then speaks of the schema
and `APEXLOAD_DATABASE_URL`, never of a local file, with advice for the
cause: a new, empty schema, keeping the old one for the build that created
it; one of APEX Load's own when another application's objects are there,
when its `schema_migrations` ledger is another tool's, or when it holds APEX
Load tables without a ledger (a partial or older APEX Load schema); or a
restore from a backup), and a database path
that is a symbolic link. Start fresh is offered for the
other SQLite causes, `corrupt` included (it only moves the files aside). Only
on that click it renames
`apexload.db` and its `-wal`, `-shm` and `-journal` files to
`apexload.pre-baseline-<UTC date-time>.db` with the same suffixes (a name
is used only when none of the four exists under it; a hot `-journal` moves
with its database, so the moved file can still be rolled back and the new
database inherits nothing; never overwriting a file, never
deleting one; on a file system without hard links, a rename after checking
the new name is free), starts on a new, empty database and shows where the old
file went, and why if the engine then did not start. If a move fails and
moving back what had moved fails too, Start fresh does not start, its error
names every file still under its new name, to be moved back by hand, and the
button is turned off; a move that gave a file its new name but could remove
neither name leaves that file under both, and is recorded the same way. A
database file (or `-wal`, `-shm`, `-journal`) that is read-only on Windows, or
locked on macOS or a BSD (Finder's Locked, an immutable or append-only flag),
or immutable or append-only on Linux (`chattr +i`, `+a`), is refused before
anything moves, with the step that clears the flag actually set (`chflags
nouchg`, `nouappnd`; a system flag needs an administrator, on macOS from
Recovery; `chattr -i`, `-a`); so is a folder that refuses the record of the
moves, with the same advice for the folder. Before its first move Start fresh records the planned
moves, and once every move succeeded (or the undo put everything back) it
removes the record; a failed undo rewrites it with the files left under
their new names. Each database has a record of its own beside it,
`.apexload-start-fresh-<key>.json`, where the key is the first 16 hex digits
of the SHA-256 of the database file name, NFC-normalised and lower-cased
(for `apexload.db`, `.apexload-start-fresh-439ad753df9942d1.json`): every
spelling of the same file on a case-insensitive file system has one record,
and no database name is too long for its record's. The record holds the
database file name, its state and its files, with names relative to the
folder (so a moved app data folder keeps them); names compare as the file
system does (NFC-normalised and case-folded on macOS and Windows, exactly
elsewhere). One database's Start fresh never touches another's record: a
record that names another database, or whose every entry is ignored, blocks
and names itself, to be inspected, and is never removed. It is written atomically and owner-only (a temporary file, flushed
and renamed over it; stale temporary files older than a minute are removed
on the next start), and removed with a few retries, the folder flushed
after; if it still cannot be removed, the Start fresh screen says so. A
crash part way through the moves leaves the planned moves: the files
already moved block. Once the last move succeeds the record is rewritten as
finished (`moved`) before it is removed, and so is a leftover record of
planned moves a later start reads as finished: one that then cannot be
removed blocks nothing, whatever the original names hold later. The record of
planned moves also holds the database file's identity (device and inode, or
volume and file index; only the inode or file index is compared, the folder
fixing the volume, since device numbers change across mounts on btrfs, NFS,
ZFS or overlay file systems) and its size and modification time (which
decide where no identity can be read). Only that file found under its
planned new name proves the move: the database file moves last, so every
move happened, the record is finished whatever the original names hold (the
new database's files), it lists nothing, and the old sidecars or database
are never sent beside the new database. A different file at the database's
name with no such proof (a new database after the kept one was renamed, or
a copy of the never-moved database restored there), or an unproven file
under the planned new name, blocks without listing anything to move, and
says not to move any of the files beside this database: delete the record
once the old database and its sidecars are found together. A record of
planned moves whose sidecars are all under their new names and whose
database file is proven moved is removed and blocks nothing. The same file under both names (the move linked the new name but
did not remove the old one) is still one move short and blocks, with the
advice to remove the extra name; a file whose original name now holds a
different file blocks with the advice to compare the two, never to move one
over the other, and then to keep the one needed: moving the listed file out
of the folder (or deleting it), or renaming the file at the original name
aside and moving the listed file back, ends that entry's block. (A record an unreleased draft wrote, the shared
`.apexload-start-fresh-stuck.json` or one named after the database file,
blocks only a database it names, or every database of its folder when it
cannot be read.) While
one of them is still under its new name the desktop app does not open the
local database at all (a `-wal` stuck under another name would make it read
as an older or emptier database, and the baseline could be built inside the
old file), offers no Start fresh, and lists each file and the name to move
it back to (or the extra name to remove, or the two files to compare), then
asks to quit and reopen APEX Load; once none is, the
record is removed and the next start goes on as usual. A record that exists
but cannot be read or parsed blocks the same way and names itself: inspect
it, or delete it once the files are back. Entries naming a file outside the
folder, another database's files, or the database itself, are flagged and ignored; nothing is ever
moved or deleted because of a record entry; ignored entries are logged. If
the list of stuck files cannot be written, the record of the planned moves
still holds the block; only when neither is left does the block last just
this session, and the screen and the error then say so: move the files back
before quitting (a later start without a record offers Start fresh again). A `.pre-baseline-` sidecar without that
record (a kept database deleted later, say) never turns it off. The diagnostics bundle (Export diagnostics)
carries a `startup_refusal` section: the cause, the reason, the scrubbed
detail and remedy, whether Start fresh was offered, and the stuck files and
the record's path; its `startup_error` is the screen's current text.

A write that names a scenario (a draft, an execution plan, a timeslot, an
external result import, a scenario schedule and its approval) while that
scenario is being deleted with a scripts-only run's last run (its unedited
auto scenario) fails with HTTP 409 `the scenario was deleted while saving;
reload and retry` (body code `scenario_deleted`; the dashboard then keeps
the draft it was saving and saves it again without the scenario), instead
of saving a row that names a deleted scenario. A
scenario draft also needs its scenario to exist when it is saved, so a save
that arrives after the delete (from a replica whose scenario list has not
caught up yet) gets the same 409. Execution plans may name scenarios that do
not exist (yet), and keep doing so.

PostgreSQL lock table: the baseline is built in one transaction that holds
about 2,600 locks at once (measured on PostgreSQL 16, about four in five of
them relation locks; the count grows a little with each schema change).
PostgreSQL's shared lock table has `max_locks_per_transaction * (max_connections
+ autovacuum_max_workers + 1 + max_worker_processes + max_wal_senders +
max_prepared_transactions)` slots shared by every session; the defaults hold
the build. A
server with a smaller table, or one busy enough that fewer than about 2,600
slots are free, fails the first start with SQLSTATE 53200 (`out of shared
memory`); the controller reports `PostgreSQL ran out of lock table space`,
names the current settings and a `max_locks_per_transaction` to set (at least
128), and leaves the database empty. Raise the setting, restart PostgreSQL and
start the controller again. Later starts at the baseline take no such locks.

PostgreSQL integer width: every schema `INTEGER` column is created as
`BIGINT`. The one-time `int4` widening of earlier releases is gone with the
other upgrade steps, because no earlier database is upgraded.

Upgrades and HA:

- **Databases at the baseline are upgraded in place.** The baseline is
  sealed: from this release on, a later release changes the schema only
  through numbered migrations, which run once at startup on a database this
  release (or a later one) created; no database needs to be recreated for a
  schema change.
- **A database created before the new schema cannot be upgraded.** A
  database an earlier build created (ledger versions 1 to 98, or APEX Load
  tables without a ledger) is refused and left unchanged; its data is not
  carried over. Start the new build on a new, empty database, or a new
  PostgreSQL schema. Keep the old database, and the earlier build, for as long
  as you need its data.
- **From a build before the baseline, all replicas move together.** Every
  controller replica of a deployment built before the baseline moves to the
  baseline release at once, on the same new database. A rolling upgrade from
  such a build is not possible: the new build refuses the old database, and
  the earlier build refuses the new one (`database schema version 100 is
  newer than supported version 98`) before it changes anything. From a
  release at the baseline or later, migrations run in place; each release's
  upgrade procedure says which rolls it supports (for this release, see
  [Upgrading an existing install to this release](#upgrading-an-existing-install-to-this-release)).
- **No rollback across a schema version without a restore.** A build refuses
  a database whose schema version is above its own, so going back to an
  earlier release means its own earlier database or a restored backup.
- **Back up before upgrading.** Nothing is backed up automatically, not
  before the baseline is built and not before a later release's migrations
  run (see [PostgreSQL Backup And Restore](#postgresql-backup-and-restore);
  for SQLite, stop the controller and copy the database file with its `-wal`
  and `-shm` files, if they exist).

Later releases add numbered migrations after the sealed baseline that run
once at startup, each in its own transaction (see **Schema migrations after
the baseline** above). Support for changing an installed database beyond running
a migration's own statements (SQLite table rebuilds, retiring objects,
statement-level validation, migration-declared triggers, functions and online
indexes, and checks that make a rolling upgrade across a migration safe) is
added with the first migration that needs it. Migration `117` adds one
nullable column; migrations `118` and `119` leave no schema object changed
(`119` turns two triggers off and on again, which needs a login that owns
the schema); migration `120` adds partial indexes, and on PostgreSQL
statistics and a trigger function body with the same refusals; the upgrade
procedure below says how to roll across them.

The controller also refuses to start with `APEXLOAD_CONTROLLER_HA=true` unless
`APEXLOAD_STORE=postgres`. The store backend is selected by `APEXLOAD_STORE`,
not by the presence of `APEXLOAD_DATABASE_URL`, which is ignored (with a
warning) on the SQLite store.

Partial runtime override rows: the dashboard, apexctl and the API store
scenario, group, run and plan entry runtime settings as partial rows, which
list the paths they override in `override_fields` (see the
[runtime override rows reference](RUNTIME_SETTINGS_PARITY.md#runtime-override-rows)).
A client can check the controller first: `GET /api/v1/dsl/config-catalog`
lists `runtime_overrides_partial` in `capabilities` on a controller that
applies partial rows path by path.

A stored runtime settings row this controller cannot use, because it cannot
decode it or its `override_fields` names a path this build does not know (a
row written by a newer replica, or a field a later release renamed), marks
only its own scenario: the scenario still loads and reloads with the rest of
the library, its `runtime_settings_issues` (on the scenario read and on the
`view=authoring` document, where the row reads as no runtime settings) lists
each unusable row, the dashboard flags it "Runtime settings need repair", and
runs and "Apply to groups" from it are refused with the reason until its
runtime settings are saved again. Rewriting the scenario for another reason keeps each unusable
row exactly as stored, values this build does not know included: the
controller's own rewrites (the reference-key backfill), a save or authoring
save that sends no runtime row for it (an undecodable row reads as none, so
sending back what was read keeps it), a copy that sends none, and a library
import rollback. A save
that sends a row of its own replaces the stored one, which is how a row is
repaired (an empty object `{}` clears it); a save that sends back a row naming
a path this build does not know is refused with the path. In the scenario
editor, "Discard stored runtime settings" on a row that needs repair (after a
confirmation naming the row) makes the next save send `{}` for that row. A
library export (and a push to a remote library, a remote diff, and a remote
run, which pushes the scenario first) of a scenario with an
unusable row is refused with 409 naming the scenario and each row, because
the bundle could carry only what this build can read; repair the scenario
before exporting it. The runtime settings editor lists the paths it does not
recognize and removes each one. A run row whose runtime settings cannot be decoded is
logged and cannot be restored for execution.

Mixed-version generators: a generator built before the script-sourced
redaction drop note leaves `AssignmentAck.script_sourced_redaction_dropped_groups`
(field 10) empty, so a run it serves shows no live note for groups whose
script credential values exceed the redaction matcher limit, although those
values are still not redacted from that generator's evidence. Upgrade the
generator fleet before relying on the note.

Device lists (`config.appium.devices`) with mixed versions: a script with a list
needs generators that advertise `device_matrix_v1`. An older generator is not
chosen for it, and refuses it if asked, so with no newer generator free the
run cannot be placed. Upgrade the generators that run Appium groups before using
a list. An older controller is not protected in this way. It does not know the
field, drops it when it reads the script, and runs the group without the list:
every VUser then opens the device the capabilities name, and saving the script
on that controller removes the list for good. No migration comes with the
field, so no schema check stops it. Upgrade every controller replica before
anyone adds a list. Before a rollback, and while replicas of mixed versions run,
stop the runs that use one and turn off their schedules. No setting turns the
feature off; to stop using it, empty the script's device list.

Release note, execution plan entries: a stored plan entry row without
`override_fields` (a v1 row) now layers over the scenario's runtime defaults.
It replaces only the sections it carries, each section whole as before; the
sections it does not carry come from the scenario's runtime settings instead
of being dropped. Before this release such a row replaced the scenario's
whole runtime settings root, so a plan entry that set only pacing ran without
the scenario's environment values, redaction rules and other sections. Check
plan entries that relied on that, and add the sections to clear to the entry.

Release note, strict runtime settings decoding: every write of a runtime
settings row (scenario create and save, run create, estimate and preflight,
remote run create, the Command Center group edit and execution plan entries)
and every debug, replay and browser replay start now decode the row strictly.
A key no runtime setting reads is refused with 400 naming its JSON path
(`unknown runtime settings key ...`, or `invalid runtime_overrides: ...` on a
debug or replay start) instead of being dropped. Stored rows are still read
leniently. Check automation that sends runtime settings for misspelled or
retired keys before upgrading; see "Unknown keys are refused" in
[RUNTIME_SETTINGS_PARITY.md](RUNTIME_SETTINGS_PARITY.md#unknown-keys-are-refused).

Release note, listed env keys need a value: the same writes now refuse a row
whose `override_fields` lists `env.KEY` with no `env` entry for `KEY` (400
naming where the row is), as debug and replay starts already did. Send `""`
to clear a variable on purpose. Rows stored before still run as they did
(the run blanks the value), a plan update may send such a stored entry row
back unchanged, and the dashboard saves them with an explicit empty value.
apexctl refuses such `--runtime-overrides` before uploading (exit 2) instead
of warning.

Run manifests record `script_content_revision` beside `script_version` and
`script_saved_at` for each group: the durable content revision (`scr-v1-...`)
of the saved script the run compiled, when the controller could read it. Runs
created before this release carry no revision.

Retained replay reports: with `config.log.redact_run_evidence` off (the default),
a replay session that finishes on this release is retained with an
`authored_request_retained` marker on its event snapshots and on its
script-request network entries. The retained report decoder deliberately fails
closed on a field it does not know, so a controller built before this release
(after a rollback, or an older replica during a rolling upgrade) answers
`retained native replay evidence is unavailable` for those reports. Nothing is
lost: the reports stay in the artifact store and read normally again once every
controller runs this release, and reports written before it read normally on
it. Upgrade every replica before relying on retained replay results, as for
partial runtime override rows above.

#### Upgrading an existing install to this release

Use this procedure to move an install of the previous release (schema
version `116`, the last migration on it; an install already at `117` runs
only `118`, `119` and `120`) to this one. Pick the case that
matches the install. Each case takes a backup before the roll, because a
backup is the only way back (see **Rolling back** below).

**Old device files are deleted.** This release deletes device videos,
screenshots and device logs from run archives once **Device evidence retention
days** (Settings › Archive & HAR retention, 7 by default) have passed, for runs
you already have too, and even when **Retention Enabled** is off. The files
cannot be brought back.

- **Before you upgrade,** either back up the archive root (or bucket) together
  with the database, or switch the deletion off until you are sure you will not
  roll back. A database backup alone is not enough: see **Rolling back** below.
- **When it starts.** Nothing is deleted in the first hour after the primary
  controller of a new version first starts. The controller stores that time under the
  archive root, so a later start, or another replica on the same archive root that takes
  over, waits only for the rest of the hour, and at least 5 minutes. At the start it logs
  one line with the number of runs that have device files past their retention
  (`runs`), when the deletion begins (`deletion_begins`) and how to change it. It
  then checks every hour and takes at most 25 runs at a time, so a large backlog
  takes hours. A controller that only runs for short sessions deletes too, once that
  hour has passed and a session lasts longer than 5 minutes. If the archive root cannot be
  written or is not kept over restarts, every start waits the full hour. If you roll back
  and restore the database from before the upgrade, a later second upgrade waits the full
  hour again, also with the same build. To have longer than an hour then, set the variable
  below to `off` before that upgrade too.
- **How to switch it off.** Before the first start, set
  `APEXLOAD_ARCHIVE_DEVICE_EVIDENCE_RETENTION_DAYS=off` on every controller. A
  whole number of days works too. The variable wins over the setting, and the
  Settings page does not show that. `0`, a negative number or a value that is
  not a whole number also keeps the files. After the start you can enter `-1` in
  the setting instead (`0` means the default of 7 days, but only through the API: the
  Settings page refuses it). The
  previous release does not accept `-1`; there you can only raise the days.
- **Where the variable goes on Kubernetes.** The Helm chart has no value for it. Its
  controller reads every key of the Secret `dataPlatform.secretName` and of the ConfigMap
  `dataPlatform.configMapName` (both `apexload-data-platform` by default) as environment
  variables. If you manage the Secret yourself (`dataPlatform.createSecret=false`, the
  default), add the key there before `helm upgrade`, or in the external store that fills
  the Secret:

  ```bash
  kubectl -n <namespace> patch secret apexload-data-platform --type merge \
    -p '{"stringData":{"APEXLOAD_ARCHIVE_DEVICE_EVIDENCE_RETENTION_DAYS":"off"}}'
  ```

  If the chart writes the Secret, patch the ConfigMap the same way, with `data` instead of
  `stringData`. The chart does not know the key, so check after the upgrade that it is
  still there (`helm upgrade --force` or a GitOps tool can remove it). A running pod does
  not pick up a new key; the pods that the upgrade starts do. With the `onprem`, `aks` and
  `eks` overlays, add the key to `configmap.yaml`; with the `local` overlay, add it to
  `env` in `controller-deployment.yaml`. **If you cannot set the variable,** enter `-1` in
  Settings within the first hour after the start.
- **What is exempt.** Only a run whose retention policy has a compliance class
  other than `standard` and keeps the run longer: its device files stay until
  that policy ends. The policy counts even when **Retention Enabled** is off.
  Pinned baselines, runs in saved comparisons and runs whose interval rows were
  pruned are not exempt; everything but the device files stays in their
  archives, and saved comparisons still work.
- **Disk.** Each deletion writes a new copy of the run's archive without the
  device files, and the old copy is removed about 35 minutes later (5 minutes
  more than the archive materialization timeout). A pass stops when about 5 GiB
  of such copies are waiting, counting the old copies from before the pass and the new ones it writes. It skips a run whose new copy does not fit in what is left of
  the 5 GiB, and one for which less than three times the size of its new copy plus 1 GiB is
  free. An archive whose new copy is larger than 5 GiB is rewritten only when no other copy
  is waiting; until then the log gives, at each pass that meets such runs, how many it met
  (at most 25, so there can be more) and the ID and size of one. A pass also stops once 25
  runs did not fit, these large ones included, or once 10 runs failed because their archive
  could not be read or rewritten. Runs without a device can be among them: the log then says
  that APEX could not check the run. Later passes take most of the failed runs last, so they
  do not keep the others waiting. With object storage the disk limits count the controller's
  local disk only.
- **Copies on another controller's disk.** With object storage and controllers that do not share
  a staging directory, the controller that archived a run can keep its own local copy, with the
  device files, after another controller deleted them from the bucket. APEX does not serve that
  copy. It goes when that controller's staging volume is removed (for a pod without a persistent
  volume, when the pod is replaced). To remove such copies on a schedule, set
  `APEXLOAD_ARCHIVE_SOURCE_RETENTION_TTL` (for example `24h`; from `1m` to `720h`, off by default)
  on every controller, once all of them run this release. **A controller cleans its own disk only
  while it leads**, that is while it holds an execution slot. A standby removes nothing, so a
  controller that archived runs and then lost its slot keeps its copies until it holds that slot
  again. With scale-out it cleans only the folder of the slot it holds (slot 0 also cleans the
  folders of slots that no controller holds, on its own disk), so a controller that changed its
  slot can keep the earlier copies too. To remove such copies sooner, replace its pod or remove
  its staging volume, as above. The
  variable covers runs collected from generators and archived while it is set. It does not cover
  runs the controller executed itself, and may not cover copies left from before it was set;
  remove those by hand. See `docs/ARCHIVE_SOURCE_RETENTION.md`.
- **Audit.** Each deletion writes the audit event
  `archive.retention.device_evidence_delete` with the run, the number of files
  and bytes by kind, and the days in force.
- **No announcements.** Deleting old device files does not publish the run to Confluence, send a
  webhook, start an automatic root-cause analysis or add an entry to the activity list. This also
  holds when another controller finishes a deletion that was interrupted.

**iPad scripts need new generators.** Upgrade the generators that run them together with
the controller, before the next iPad run. This is about scripts for an iPad or iPhone on
your own Appium server, not on a device cloud. The controller gives such a script only to a generator that advertises
`device_ios_v2`. If there is none, the whole run ends `FAILED` before it starts, its load
too, and the reason names each older generator: `<generator address> does not advertise
required runtime feature device_ios_v2`.

**Update all load generators with the controller.** An older one still waits for the
device when load stages add devices to an Appium group during the run, which holds up the
load's own ramp. It also does not send why a device did not open, so the run's error has no
reason.

**Logs give short reasons for device steps.** The generator's and the controller's logs give
APEX's own short reason for a failed device step or session, because the Appium driver's
words can name the device. They also leave out the selector and the name of a missing step
setting. Read the full error of a failed step, or of a session that did not open, in the run's
**Device** tab. The session of a shared teardown (**Init/teardown once per group**) that
does not open is not in that tab: the log line is all there is. If it says that no session
opened in time for the shared teardown, raise `APEXLOAD_TEARDOWN_TIMEOUT` (30 s unless set)
on the generator. A session that did not
close cleanly (`protocol teardown failed`) is not in that tab either: read the Appium
server's own log. An error that APEX finds before it asks the
device, such as a missing parameter or secret, is normally logged in full.

**A device that does not open no longer fails a run with load.** This is about Appium
groups without a device list, on Android too, except arrival-rate groups and groups of
several devices that initialize **At once** (**Init/teardown once per group** in the
scenario builder). Before, the run failed when such a group's
device session did not open. Now the load goes on and the run ends `COMPLETE`, with a
failed **Device session** row in its results. A pipeline that relied on that failure can
now pass with nothing measured. A run whose groups are all device groups still ends
`FAILED` when no device opens. To make the pipeline fail, add the
[device gates](CICD_INTEGRATION.md#device-gates) to the scenario before its first run
after the upgrade: a `minimum_count` rule for each device step finds 0 and fails the run, and the
`no-app-crashes` SLA cannot be judged, which fails the build too.

**What runs at the first start.** The first controller of this release that
starts runs four migrations, `117`, `118`, `119` and `120`. Each runs in a
transaction of its own under the initialization lock (see **Schema
migrations after the baseline** above), so replicas that start together
migrate once. The start log has one `applied schema migration` line for
each. `117` adds one nullable column, and `120` adds partial indexes (and,
on PostgreSQL, statistics and a new body for one trigger function); `118` and `119` leave no
table, column, index, trigger or function changed, although `119` turns two
triggers off and on again while it runs (see below):

- **`117` `archive-collection-source-processes`** adds the nullable column
  `source_processes_json` to `run_archive_collection_intents`, on SQLite and
  PostgreSQL (LC-15). Rows written before it keep `NULL`, meaning no
  generator process is known for the run's archive sources.

- **`118` `scaleout-backfilled-quota-resize`** changes data only, on SQLite
  and PostgreSQL. Migration `109` backfilled the quota reservation of a
  profile-driven run too low (SO-14). For an in-window, load-generating run
  whose ledger row is `active` with no grant ID (a run never granted to a
  worker slot), `118` raises `reserved_vusers` in `test_quota_reservations`
  and on the run. It raises only a row that is
  still exactly as `109` wrote it: created before `109` was applied, and
  never updated since. It never lowers a figure and locks no lease row. If
  every active run started after `109` was applied, it changes nothing.
- **`119` `scaleout-slot-guard-reset`** runs on PostgreSQL only; on SQLite
  it does nothing. It locks `scheduler_leases` in `EXCLUSIVE` mode for its
  short transaction, so lease renewals wait for it. If a worker-slot lease
  (`controller-execution-slot-<n>`) is live, it changes nothing. Otherwise
  it marks the slot guard and the slot `0` lease row as not slot-aware
  (SO-62). The next slot-aware renewal of slot `0`, by a scale-out
  controller that holds it, marks them again. Until then no controller can
  take a worker slot. With scale-out off this changes nothing that a
  controller relies on, because slot `0` renewals are not slot-aware then.

  To change the slot `0` row, `119` turns the slot guard triggers on
  `scheduler_leases` (`apexload_scheduler_leases_slot_guard` and
  `apexload_scheduler_leases_slot_after_guard`) off and on again inside its
  transaction. It does so only when no worker-slot lease is live and that
  row is still marked slot-aware, which is the usual state of a scale-out
  fleet drained to one slot (Case 3), not of an install that never ran
  scale-out. `ALTER TABLE ... DISABLE TRIGGER` needs the login to own
  `scheduler_leases`, so a login that writes rows but does not own the
  schema fails `119`: it is rolled back, `117` and `118` stay applied, and the start
  fails saying the login lacks a privilege. Start once with a login that
  owns the schema (see **Schema migrations after the baseline** above).
  Until `119` has run, the previous release refuses the database as well,
  since `117` and `118` are newer than it supports.
- **`120` `scaleout-slot-guard-cost`** matters on PostgreSQL; on SQLite it
  only adds the same six partial indexes, which stay empty there. With scale-out off (or under an older build), every slot
  `0` renewal on PostgreSQL ran all of the slot guard's checks for
  worker-owned work and rewrote the guard row; on a database that kept
  finished worker runs from a time scale-out was on, that read whole tables
  (measured on PostgreSQL 16 with 20,000 finished worker runs: 11.3 ms per
  renewal before, 0.47 ms after). `120` gives
  `apexload_guard_scheduler_leases_slot_aware` a body that refuses the same
  writes, apart from no longer reading `scheduler_leases.worker_lease_until`
  (nothing writes it since `115`), and rewrites the guard row only when it
  changes. It adds six partial indexes that hold only open worker-owned rows
  (`idx_tests_execution_slot`, `idx_tests_grant_slot`,
  `idx_replay_session_leases_expires_at_execution_slot`,
  `idx_provisioning_requests_status_execution_slot`,
  `idx_capacity_instance_intents_state_execution_slot` and
  `idx_live_tables_owner_lease_name`), five extended statistics objects
  (`apexload_stx_*`) and runs `ANALYZE` on `tests`, `replay_session_leases`,
  `provisioning_requests` and `capacity_instance_intents`. The indexes are
  built with plain `CREATE INDEX` in the migration's transaction, so writes
  to those tables (and to `live_tables`) wait until the migration commits,
  `ANALYZE` included: 261 ms on a test database with 50,000 runs, growing
  with the size of `tests` and `live_tables`. On a large install, migrate in
  a quiet window with no runs active; a controller of the previous release
  that writes two of these tables in one transaction can also deadlock with
  the migration, and if the migration is the one aborted, the new
  controller's start fails and must be retried. Like `119`, it needs a
  login that owns the schema; with one that does not, `119` already fails
  before `120` runs.

**Controllers of the previous release after the migrations.**

- A previous-release controller that is already running can keep going:
  the tables, triggers and functions its statements use are unchanged,
  apart from `117`'s added nullable column, which its statements do not
  name, and `120`'s slot guard body, which refuses the writes the earlier
  body refused.
- A previous-release controller that starts or restarts after the
  migrations is refused (`database schema version 120 is newer than
  supported version 116; a later build created it`), and the database is
  left unchanged. This covers an old pod that crashes during the roll, and
  any rollback.
- Finish each roll promptly rather than running the two releases side by
  side.

**Case 1: one controller with scale-out off.** This is SQLite or
PostgreSQL, with `APEXLOAD_CONTROLLER_HA` unset.

1. Stop the controller. On Kubernetes, scale its Deployment to zero
   (`kubectl -n <namespace> scale deployment/apexload-controller --replicas=0`)
   and wait until the pod is gone.
2. Back up the database. For PostgreSQL, see
   [PostgreSQL Backup And Restore](#postgresql-backup-and-restore). For
   SQLite, copy the database file (`APEXLOAD_DB`) together with its `-wal`
   and `-shm` files, if they exist. On Kubernetes no controller pod is left
   to copy from, so mount the volume in a temporary pod. The commands below
   are for the `local` overlay, and `local-kind`, which builds on it:
   namespace `apexload-local`, PVC `apexload-controller-data`, database
   `/var/lib/apexload/apexload.db`. The pod runs as the controller's user
   (`65532:65532`, the local overlay's `securityContext`), so files it
   writes back on a rollback belong to the controller: on the hostPath
   provisioners of Docker Desktop (`kubeadm` or `kind` mode), `fsGroup` does
   not re-own files, and a file owned by your workstation's user would be
   read-only to the controller.

   The pod's image, `busybox:1.36`, comes from Docker Hub, while the local
   overlay otherwise runs only local images. If the cluster cannot pull
   from Docker Hub, provide the image first. In `kubeadm` mode, run
   `docker pull busybox:1.36` while online: the cluster uses the local
   Docker images, and the default pull policy for a fixed tag
   (`IfNotPresent`) takes that copy. In `kind` mode, push it to the local
   registry (`docker tag busybox:1.36 localhost:5001/busybox:1.36`, then
   `docker push localhost:5001/busybox:1.36`) and set
   `image: localhost:5001/busybox:1.36`. Any other image with `sh`,
   `sleep`, `test`, `ls`, `rm`, `mv`, `cp` and `tar` (`kubectl cp` needs `tar` too) works:
   the rollback and the recovery below use the same pod. Save this as
   `apexload-db-copy.yaml`:

   ```yaml
   apiVersion: v1
   kind: Pod
   metadata:
     name: apexload-db-copy
   spec:
     restartPolicy: Never
     securityContext:
       runAsNonRoot: true
       runAsUser: 65532
       runAsGroup: 65532
       fsGroup: 65532
       seccompProfile:
         type: RuntimeDefault
     containers:
       - name: copy
         image: busybox:1.36
         command: ["sleep", "3600"]
         securityContext:
           allowPrivilegeEscalation: false
           capabilities:
             drop: ["ALL"]
         volumeMounts:
           - name: data
             mountPath: /data
     volumes:
       - name: data
         persistentVolumeClaim:
           claimName: apexload-controller-data
   ```

   Then copy the files out. The last copy is the archive root, which the local overlay
   keeps on the same volume (`/var/lib/apexload/archives`). Leave it out only when device
   file deletion is switched off (see **Old device files are deleted** above) or the
   archives are in a bucket. The pod stops after an hour: for a large archive root, raise
   the `3600` first. With PostgreSQL there is no database file on the volume: run only
   the `mkdir`, `apply` and `wait` commands of the first part (in brackets), leave out the rest
   of that part, and then run the last command, which copies the archives.

   ```bash
   (
     set -e
     mkdir -p backup
     kubectl -n apexload-local apply -f apexload-db-copy.yaml
     kubectl -n apexload-local wait --for=condition=Ready pod/apexload-db-copy \
       --timeout=120s
     kubectl -n apexload-local exec apexload-db-copy -- sh -c \
       'cd /data && tar -cf - apexload.db $(ls apexload.db-wal apexload.db-shm 2>/dev/null)' \
       > ./backup/db.tar
     tar -tf ./backup/db.tar > /dev/null
     rm -f ./backup/apexload.db ./backup/apexload.db-wal ./backup/apexload.db-shm
     tar -xf ./backup/db.tar -C ./backup
     echo "database copy is complete"
   )
   kubectl -n apexload-local exec apexload-db-copy -- \
     tar -cf - -C /data archives > ./backup/archives.tar &&
     tar -tf ./backup/archives.tar > ./backup/archives.list &&
     grep -q '/manifest\.json$' ./backup/archives.list &&
     echo "archive copy is readable"
   ```

   Delete the pod only after this printed both `database copy is complete` and `archive copy is
   readable`. With PostgreSQL only `archive copy is readable` counts. The first is missing when a
   file of the database could not be copied. The second is
   missing when the archive copy failed or holds no run archive (no `manifest.json`). Only an
   install that has never archived a run has none:

   ```bash
   kubectl -n apexload-local delete pod apexload-db-copy
   ```

   On a host without Kubernetes, pack the controller's archive folder. It is the one that
   `APEXLOAD_ARCHIVE_DIR` names in the controller's own environment, for example in its
   service file. If it is not set there, the folder is `apexload/archives` in the cache
   folder of the user who runs the controller: `~/.cache` on Linux (or `$XDG_CACHE_HOME`),
   `~/Library/Caches` on a Mac. A service without a home folder uses the system's temporary
   folder instead, such as `/tmp/apexload/archives`. Set the variable in your shell first.
   Write the full path, such as `/home/<user>/.cache/apexload/archives`, without a slash at the
   end. Do not write `~`: the shell does not replace it inside the quotes:

   ```bash
   APEXLOAD_ARCHIVE_DIR="<full path of the archive folder of the controller>"
   mkdir -p backup
   tar -cf backup/archives.tar \
     -C "${APEXLOAD_ARCHIVE_DIR:?set it to the archive folder of the controller}" . &&
     tar -tf backup/archives.tar > backup/archives.list &&
     grep -q '/manifest\.json$' backup/archives.list &&
     echo "archive copy is readable"
   ```

   Go on only when it printed `archive copy is readable`, as above.
   With an archive bucket, copy the bucket or rely on its versioning instead.

3. Start this release on the same database: apply this release's manifests
   or chart, and scale the Deployment back to one replica.
4. Check that the start log shows migrations `117`, `118`, `119` and `120`
   (only `118`, `119` and `120` on an install already at `117`) and that
   `/api/v1/system/readiness` answers `200`.

Peer TLS does not apply here: with scale-out off there is no peer hop.

**Case 2: an HA pair with scale-out off.** This is
`APEXLOAD_CONTROLLER_HA=true`, PostgreSQL and two replicas.

1. Back up the PostgreSQL database. A rollback loses everything written
   after this backup, and runs in flight at that moment come back in the
   state they had then. For a clean cut and no mixed window at all, scale
   the Deployment to zero first and accept a short outage.
   Unless device file deletion is switched off (see **Old device files are
   deleted** above), also back up the archives, right after the database: copy the archive
   bucket (or rely on its versioning), or pack the archive root (`APEXLOAD_ARCHIVE_DIR`)
   with the pod and the archive `tar` command of Case 1 (the one that writes `archives.tar`), with
   your own namespace, volume claim and folder. To restore, use the `mv` and `tar` commands
   under **Rolling back**.
2. Roll the controller Deployment (`helm upgrade`, or render and apply the
   `*-ha` overlay):
   - The first new pod runs the migrations.
   - The old leader keeps the execution lease until it is replaced, then
     hands it over as in any HA roll. Runs in flight follow their failover
     policy.
   - If you scaled to zero in step 1, scale back to two replicas.
3. Check that both replicas are ready and that the lease is held
   (`execution_lease` in any replica's `/api/v1/system/execution-readiness`
   answer).

**Case 3: a scale-out fleet from the previous release.** This is
`APEXLOAD_CONTROLLER_SCALE_OUT=true`. The envelope (`apexload-peer-v4`) and
the peer key ring format are the same in both releases, so the peer HMAC
Secret stays as it is. Two things change:

- **Peer TLS is required in production.** With `APEXLOAD_ENV=production`,
  a scale-out controller of this release refuses to start without peer TLS
  or the mesh attestation, and the Helm chart fails rendering (see
  [Controller peer transport security](#controller-peer-transport-security)).
- **The peer listener is on by default.** A fleet that left
  `APEXLOAD_CONTROLLER_PEER_ADDR` unset moves its peer hop from the API
  port to `:8090`. The previous release's `*-scaleout` overlays and Helm
  chart already set `:8090`.

The previous release also misreads a sender's controller ID that contains
`/` (the default, `<hostname>/<uuid>`, when `APEXLOAD_CONTROLLER_ID` is not
set): it refuses internal commands from a controller of this release that
holds a worker slot (`403`, logged as "internal peer command rejected …
sender execution lease term has ended or been superseded"). Over plain HTTP
the other direction works, so with an old primary and new workers, starts on
worker slots still run, but the workers' wake-ups to the primary (for
example `promotion-wake`) are lost, and a queued test may start late. This
is one more reason to drain to one slot before the roll (step 2).

Steps:

1. Put peer TLS, or the mesh attestation, in place before the roll:
   - **Peer TLS:** create the Secret `apexload-controller-peer-tls`
     (`tls.crt`, `tls.key` and `ca.crt`, with the DNS SAN peers verify).
     This release's `*-scaleout` overlays mount it, and a pod whose Secret
     is missing does not start. In Helm, set
     `controller.scaleOut.peerCASecretName` together with either
     `controller.scaleOut.peerListenerTLSSecretName` or, for
     controller-wide TLS, `peerTLSSecretName`. Rendering fails without
     `peerCASecretName`.
   - **Mesh attestation:** under a STRICT mutual-TLS mesh, set
     `controller.scaleOut.peerMeshMTLS=true` in Helm. In the overlays,
     remove the five peer TLS env entries, the `controller-peer-tls` volume
     mount and the `controller-peer-tls` volume, and add
     `APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true`.

   Controllers of the previous release do not read the new Secret, so
   creating it changes nothing for them. Check that `APEXLOAD_GENERATORS`
   is identical on every replica.
2. Drain to one slot. Set `controller_scaling.max_slots = 1`
   (`PUT /api/v1/system/settings` or **Settings → Controllers**), then
   drain every worker slot
   (`POST /api/v1/system/controllers/slots/{slot}/drain`). Then wait
   until `GET /api/v1/system/controllers` shows `scale_state.desired_slots`
   at `1`, empty `draining_slots`, `manual_drain_slots` and `retired_slots`,
   and no entry in `controllers` with an `execution_slot` of `1` or more. (With
   `max_slots` lowered first, an idle drained slot is dropped from every list
   rather than shown as retired.)
3. Scale the controller Deployment to one replica. With controller
   autoscaling, first pause the controller `ScaledObject` with the
   annotation `autoscaling.keda.sh/paused-replicas: "1"`. For no mixed
   window at all, scale to zero instead (with autoscaling, set the
   annotation to `"0"`, since KEDA holds the Deployment at the paused count)
   and accept a short outage.

   Scaling to one can remove the primary: in fixed mode, and behind a KEDA
   pause, nothing sets `controller.kubernetes.io/pod-deletion-cost` on the
   slot `0` holder, so the ReplicaSet may delete it, and its runs in flight
   fail over according to their policy. To keep it, find its pod in
   `GET /api/v1/system/controllers` (the `controllers` entry with an
   `execution_slot` of `0`; its `id` is `<pod name>/<UUID>` unless
   `APEXLOAD_CONTROLLER_ID` is set). Then either wait until the runs on
   slot `0` have finished, or, before you scale or set the pause annotation,
   give that pod a higher deletion cost than the others:

   ```bash
   kubectl -n <namespace> annotate pod <pod name> \
     controller.kubernetes.io/pod-deletion-cost=1000 --overwrite
   ```

   The roll in step 5 replaces that pod, and the annotation with it.
4. Back up the PostgreSQL database now, after the drain, so that the backup
   holds no worker-slot runs or slot state. With controllers at zero the
   backup is a clean cut; with one replica running, slot `0` keeps writing.
   A rollback loses everything written after this backup.
   Unless device file deletion is switched off (see **Old device files are
   deleted** above), also back up the archives, right after the database: copy the archive
   bucket (or rely on its versioning), or pack the archive root (`APEXLOAD_ARCHIVE_DIR`)
   with the pod and the archive `tar` command of Case 1 (the one that writes `archives.tar`), with
   your own namespace, volume claim and folder. To restore, use the `mv` and `tar` commands
   under **Rolling back**.
5. Roll: run `helm upgrade`, or render and apply this release's `*-scaleout`
   overlay and scale back up. The on-prem render script refuses an
   `--output` that already exists, so use a new path, or delete the old
   file, each time you render. The first new pod runs the migrations. With
   controller autoscaling, KEDA keeps the paused count: after a pause at
   `"0"`, set the annotation to `"1"` once the roll is applied.
   [Switching an existing scale-out fleet to peer TLS, or onto the dedicated
   peer port](#controller-peer-transport-security) describes the short window
   in which new TLS controllers run beside the old plain-HTTP primary: their
   forwards to it get retryable `503`s.
6. When every replica runs this release and is ready, remove the pause
   annotation and restore `controller_scaling.max_slots`. Then check that
   `GET /api/v1/system/controllers` lists every controller live, and that
   worker slots open again.

**Rolling back.** There is no down-migration, and a previous-release build
refuses the migrated database. To go back:

1. Stop every controller of this release. With controller autoscaling,
   first pause the controller `ScaledObject` at
   `autoscaling.keda.sh/paused-replicas: "0"` (or delete it): otherwise KEDA
   scales the Deployment back up to its minimum (by default
   `max(2, 1 + standbys)`), and this release's pods run `117` to `120`
   again on the restored database, which the previous release then
   refuses. Keep the pause until the previous release is deployed. Then
   scale the Deployment to zero and wait until no controller pod is left.
2. Restore the backup. Everything written after the backup is lost; if that
   is not acceptable, roll forward with a fix instead.

   When you upgrade again later, the new release starts deleting old device files again, a
   full hour after its first start on the restored database. To keep them, set
   `APEXLOAD_ARCHIVE_DEVICE_EVIDENCE_RETENTION_DAYS=off` before that start.

   Restore the archive root or bucket from the same moment too. If you restore
   only the database, every run whose device files were deleted since the backup
   loses its whole archive, not only its video: the restored database names the
   old copy, which is gone, and the report and transactions answer `404`
   "archive not found". The audit events in the database you are about to
   replace list those runs, so save that list first:
   `SELECT resource_id, created_at FROM audit_events WHERE action = 'archive.retention.device_evidence_delete';`
   For SQLite, run it on a copy of the database, as shown below.
   If you have no archive backup, see **Runs whose archive is missing after a
   rollback** below.

   For PostgreSQL:
   - Restore the dump into an empty database (`pg_restore`, or `psql` for a
     plain-SQL dump), or use point-in-time recovery to a moment before the
     first controller of this release started. Managed point-in-time
     recovery usually creates a new server. To reuse the original database,
     drop and re-create it first, while no controller runs.
   - Keep the schema name: the revision-tracking functions are pinned to it
     (`trigger_functions_changed`). Restore as a login that owns the schema
     (for example `pg_restore --no-owner --role=<owner login>`), so that a
     later upgrade can migrate it.
   - If the restore went to a new database or server, update
     `APEXLOAD_DATABASE_URL` in the `apexload-data-platform` Secret (Helm:
     `dataPlatform.secretName`) before you deploy the previous release in
     step 3. When the chart writes that Secret
     (`dataPlatform.createSecret=true`), deploy the previous chart with
     `helm upgrade` and the new `dataPlatform.databaseUrl` instead of
     `helm rollback`, which would put back the old URL.
   - Check the counts listed in
     [PostgreSQL Backup And Restore](#postgresql-backup-and-restore).
   - If you packed the archive root, leave out the blocks below that save the list and copy the
     SQLite database. On Kubernetes, create the pod with the block that ends in `ls -ln /data`,
     follow the text about `archives.before-rollback` under it, and then run only the archives
     block, in the folder that holds `backup`. Without Kubernetes, use the block for that
     further below. Go on only when the block printed `archives are restored`.

   For SQLite, first save the list of runs. The `busybox` pod has no
   `sqlite3`, so copy the database out together with its `-wal` and `-shm` files, into a
   folder of its own and not over your backup, and run `sqlite3` on your machine. On
   Kubernetes, use the pod from Case 1 (it stops after an hour: if it is still listed but
   no longer runs, delete it first):

   ```bash
   (
     set -e
     mkdir -p after-upgrade
     kubectl -n apexload-local apply -f apexload-db-copy.yaml
     kubectl -n apexload-local wait --for=condition=Ready pod/apexload-db-copy \
       --timeout=120s
     kubectl -n apexload-local exec apexload-db-copy -- sh -c \
       'cd /data && tar -cf - apexload.db $(ls apexload.db-wal apexload.db-shm 2>/dev/null)' \
       > ./after-upgrade/db.tar
     tar -tf ./after-upgrade/db.tar > /dev/null
     rm -f ./after-upgrade/apexload.db ./after-upgrade/apexload.db-wal ./after-upgrade/apexload.db-shm
     tar -xf ./after-upgrade/db.tar -C ./after-upgrade
     sqlite3 ./after-upgrade/apexload.db "SELECT resource_id, created_at FROM audit_events
       WHERE action = 'archive.retention.device_evidence_delete';" > device-files-deleted.txt
     echo "list is saved, lines in it: $(wc -l < device-files-deleted.txt)"
   )
   ```

   Go on only when it printed `list is saved`: the next steps replace the database, and the
   list cannot be made after that. `0` lines is right only when this release deleted no device
   files, for example because deletion was switched off or the release ran for less than an
   hour. Otherwise find out first why the list is empty.

   Then delete the `-wal` and `-shm` files this release left next to the
   database file, then copy back the files the backup holds, all together.
   On Kubernetes, use the pod from Case 1, which writes the files as the
   controller's user, and check that `ls -ln` shows them owned by
   `65532 65532`:

   ```bash
   kubectl -n apexload-local apply -f apexload-db-copy.yaml
   kubectl -n apexload-local wait --for=condition=Ready pod/apexload-db-copy \
     --timeout=120s
   kubectl -n apexload-local exec apexload-db-copy -- ls -ln /data
   ```

   If this lists an `archives.before-rollback`, an earlier rollback left it. Rename it, for
   example to `archives.earlier-rollback`, before you go on. Do not delete or replace
   `/data/archives` because of it. Then copy the database back. The files first go to the
   volume under new names, so a copy that breaks off changes nothing:

   ```bash
   (
     set -e
     kubectl -n apexload-local exec apexload-db-copy -- rm -f \
       /data/apexload.db.new /data/apexload.db-wal.new /data/apexload.db-shm.new
     kubectl -n apexload-local cp ./backup/apexload.db apexload-db-copy:/data/apexload.db.new
     for f in apexload.db-wal apexload.db-shm; do
       if [ -e ./backup/$f ]; then
         kubectl -n apexload-local cp ./backup/$f apexload-db-copy:/data/$f.new
       fi
     done
     kubectl -n apexload-local exec apexload-db-copy -- sh -c 'set -e
       cd /data
       rm -f apexload.db-wal apexload.db-shm apexload.db-wal.old
       mv apexload.db.new apexload.db
       for f in apexload.db-wal apexload.db-shm; do
         if [ -e $f.new ]; then mv $f.new $f; fi
       done'
     echo "database is restored"
   )
   ```

   If it did not print `database is restored`, run this block again before you go on. Then
   restore the archives:

   ```bash
   if [ -e ./backup/archives.tar ]; then
     tar -tf ./backup/archives.tar > /dev/null &&
       kubectl -n apexload-local exec apexload-db-copy -- sh -c \
         '[ ! -e /data/archives.before-rollback ] &&
           mv /data/archives /data/archives.before-rollback' &&
       kubectl -n apexload-local exec -i apexload-db-copy -- \
         tar -xf - -C /data < ./backup/archives.tar &&
       echo "archives are restored" ||
       echo "THE ARCHIVES WERE NOT RESTORED"
   else
     echo "NO ./backup/archives.tar HERE: THE ARCHIVES WERE NOT RESTORED"
   fi
   kubectl -n apexload-local exec apexload-db-copy -- ls -ln /data /data/archives
   ```

   Go on only when it printed `archives are restored`. If it says `NO ./backup/archives.tar
   HERE`, nothing was changed: go to the folder that holds your `backup` folder and run this
   block again. Only if you made no archive backup, go on without it, and see **Runs whose
   archive is missing after a rollback** below.

   If it says only `THE ARCHIVES WERE NOT RESTORED`, look at `archives.before-rollback`. Only
   if this rollback made that folder (it was not in the list before you first ran this
   block), a try broke off while it unpacked: in the pod, delete the half-unpacked
   `/data/archives`, if there is one, rename `/data/archives.before-rollback` back to
   `/data/archives`, and run this archives block again. If there is no such folder, nothing was
   changed: the backup could not be read, or the pod could not be reached. If the folder is from an earlier
   rollback, `/data/archives` is your complete current archive root: do not delete it.
   Rename the old folder as above and run this archives block again. When the archives are
   restored, delete the pod:

   ```bash
   kubectl -n apexload-local delete pod apexload-db-copy
   ```

   The volume needs room for both archive folders. Delete `archives.before-rollback` once the
   old runs open again. Without Kubernetes, do the same as the controller's user, in the
   folder that holds `backup`, with `APEXLOAD_ARCHIVE_DIR` set in your shell as for the
   backup. The first command checks that this user can read the whole backup, before anything
   is moved:

   ```bash
   tar -tf backup/archives.tar > /dev/null &&
     [ ! -e "${APEXLOAD_ARCHIVE_DIR:?set it to the archive folder of the controller}.before-rollback" ] &&
     mv "$APEXLOAD_ARCHIVE_DIR" "$APEXLOAD_ARCHIVE_DIR.before-rollback" &&
     mkdir "$APEXLOAD_ARCHIVE_DIR" &&
     tar -xpf backup/archives.tar -C "$APEXLOAD_ARCHIVE_DIR" &&
     echo "archives are restored" ||
     echo "THE ARCHIVES WERE NOT RESTORED"
   ```

   Go on only when it printed `archives are restored`. If it says that the archives were not
   restored, look for a folder with the archive folder's
   name and `.before-rollback` at the end:
   - There is none: nothing was moved. Correct what the error names and run the block again.
   - This try made it: delete the new, half-unpacked archive folder, if there is one, rename
     the `.before-rollback` folder back to the archive folder's name, and run the block again.
   - It is from an earlier rollback: the archive folder is your complete current one, so do not
     delete it. Rename the old `.before-rollback` folder, for example to
     `archives.earlier-rollback`, and run the block again.

3. Deploy the previous release on the restored database. With Helm, use
   `helm rollback <release> <revision>` to the revision before the upgrade.
   The previous chart's values schema rejects
   `controller.scaleOut.peerListenerTLSSecretName` and
   `controller.scaleOut.peerMeshMTLS`, so remove those keys first if you
   deploy it with `helm upgrade` instead. With Kustomize, render and apply
   the previous release's overlay (to a new `--output` path for the on-prem
   render script, which refuses one that exists). Then start it: scale up, or remove the
   pause (after a Helm rollback, check that the annotation is still on the
   `ScaledObject` until then).
4. For a scale-out fleet, the restored database is the one backed up in
   Case 3 step 4, so it still has `controller_scaling.max_slots = 1` and
   worker slots stay closed. Once every replica runs the previous release
   and is ready, restore `controller_scaling.max_slots`, and check that
   `GET /api/v1/system/controllers` shows the worker slots held again.

**Runs whose archive is missing after a rollback.** First open the report of each run on the
list you saved. Only a run that answers `404` "archive not found" needs the steps below: the
old copy of a run whose device files were deleted in the last 35 minutes or so before you
stopped the controller can still be there.

The newer copy, without the device files, is still on disk under
`<archive root>/_publication/<token>/<run id>/`. `<token>` is a random ID that APEX made
for that copy, and it is in no list. This finds the folder:

```bash
ls -d <archive root>/_publication/*/<run id>
```

On Kubernetes, run it in the pod from Case 1. The rollback deleted that pod, so create it
again first (it stops after an hour: if it is still listed but no longer runs, delete it
before this):

```bash
kubectl -n apexload-local apply -f apexload-db-copy.yaml
kubectl -n apexload-local wait --for=condition=Ready pod/apexload-db-copy --timeout=120s
kubectl -n apexload-local exec apexload-db-copy -- \
  sh -c 'ls -d /data/archives/_publication/*/<run id>'
```

A controller catalogs an archive again when the run has no row in `run_archives` and the archive lies in
`<archive root>/<run id>/`. **This recovery has not been tried against the
previous release.** A test of this release covers only that the run is picked
up again. Try one run first, and check its report before you do the others. For each run:

1. Stop every controller and back up the database.
2. Copy the folder that `ls` printed to
   `<archive root>/<run id>/`, with the same owner. If there are several copies,
   take the one with the newest `manifest.json`. If `<archive root>/<run id>/`
   exists already, move it out of the archive root first.
3. Delete the run's catalog row:
   `DELETE FROM run_archives WHERE test_id = '<run id>';`
   On Kubernetes with SQLite, keep the controller stopped, copy the database out, edit the
   copy and copy it back, with the pod from Case 1:

   ```bash
   (
     set -e
     mkdir -p edit
     kubectl -n apexload-local apply -f apexload-db-copy.yaml
     kubectl -n apexload-local wait --for=condition=Ready pod/apexload-db-copy \
       --timeout=120s
     kubectl -n apexload-local exec apexload-db-copy -- sh -c \
       'if [ -e /data/apexload.db-wal.old ]; then
         echo "STOPPED: an earlier edit broke off. Finish it by hand first." >&2; exit 1
       fi'
     kubectl -n apexload-local exec apexload-db-copy -- sh -c \
       'cd /data && tar -cf - apexload.db $(ls apexload.db-wal apexload.db-shm 2>/dev/null)' \
       > ./edit/db.tar
     tar -tf ./edit/db.tar > /dev/null
     rm -f ./edit/apexload.db ./edit/apexload.db-wal ./edit/apexload.db-shm
     tar -xf ./edit/db.tar -C ./edit
     sqlite3 ./edit/apexload.db "DELETE FROM run_archives WHERE test_id = '<run id>';
       PRAGMA wal_checkpoint(TRUNCATE);"
     kubectl -n apexload-local cp ./edit/apexload.db apexload-db-copy:/data/apexload.db.new
     kubectl -n apexload-local exec apexload-db-copy -- sh -c 'set -e
       cd /data
       rm -f apexload.db-shm
       if [ -e apexload.db-wal ]; then mv apexload.db-wal apexload.db-wal.old; fi
       mv apexload.db.new apexload.db
       rm -f apexload.db-wal.old'
     echo "database is edited"
   )
   ```

   Do not start the controller until it printed `database is edited`.

   The checkpoint puts the change into `apexload.db` itself, so only that file goes back. It
   replaces the database only once it is complete on the volume. If the block did not print
   `database is edited`, correct what the error names and run it again.

   If the block says `STOPPED: an earlier edit broke off`, an earlier try ended while it replaced
   the database, and `apexload.db` on the volume can lack its last changes. Do not start the
   controller and do not copy that database. If there is an `apexload.db.new`, it is the
   complete, edited database of that try. Finish by hand:

   ```bash
   kubectl -n apexload-local exec apexload-db-copy -- sh -c 'set -e
     cd /data
     if [ -e apexload.db.new ]; then
       if [ -e apexload.db-wal ] || [ apexload.db -nt apexload.db.new ]; then
         echo "STOPPED: the database was used since. Do not replace it." >&2; exit 1
       fi
       mv apexload.db.new apexload.db
       rm -f apexload.db-wal.old
       echo "database is edited"
     else
       rm -f apexload.db-wal.old
       echo "only a leftover file was removed"
     fi'
   ```

   - `database is edited`: the edit of the earlier try is complete. Run the edit block again
     only for another run.
   - `only a leftover file was removed`: this does not show that the run's row is deleted. Run
     the edit block again for the same run. That does no harm if the row is already gone.
   - `STOPPED: the database was used since`: nothing was changed. A controller ran after the
     earlier try, and what it wrote is only in `apexload.db`. The last changes from before that
     try can be only in `apexload.db.new`. To go on with the current database, rename
     `apexload.db.new` and `apexload.db-wal.old` in the pod, for example to
     `earlier-edit.db` and `earlier-edit.wal`, so that both are kept, and run the edit block
     again.

   Delete the pod before you start the controller.
4. Start the controller. It checks the files against the manifest and catalogs
   the archive again. Then open the run's report.

These steps are for archives on a filesystem. With object storage, restore the
run's old prefix from bucket versioning or a bucket backup instead. The steps do
not bring the device files back.

#### Rolling upgrades and disabling scale-out

When rolling multi-controller scale-out replicas (`APEXLOAD_CONTROLLER_SCALE_OUT=true`):

- **Replica headroom & graceful termination:** Run `desired_slots + APEXLOAD_CONTROLLER_STANDBYS` controller replicas so at least one warm standby is ready to adopt each worker or primary slot while pods rotate. Keep `terminationGracePeriodSeconds: 90` on controller pods so a terminating slot holder releases its lease and detaches armed `continue`-policy runs cleanly for standby adoption.
- **Mixed-version DB trigger guard:** While worker execution slots `>= 1` or non-zero-slot runtime state are active, PostgreSQL triggers refuse `controller-execution-leader` (slot `0`) acquisition by legacy non-slot-aware builds, preventing an older replica from taking slot `0` and corrupting multi-slot ownership during a mixed-version rollout. The reverse holds too: a worker slot can be taken only after slot `0` has renewed under a scale-out controller. On a direct upgrade while an older (or scale-out-disabled) controller still holds slot `0`, new replicas wait as standbys until that controller is replaced, instead of taking a worker slot and failing its next renewal.
- **Standby retirement (`Q2`):** Excess idle standbys targeted for scale-in enter `retiring` state—answering `503` (`reason: "retiring"`) on `/api/v1/system/readiness` and receiving `controller.kubernetes.io/pod-deletion-cost: "-2147483647"`—before desired replica count drops. The primary lowers the count only after it has read the annotation back from the Kubernetes API, the retiring pod is not ready, and every other non-terminating controller pod is ready. Once it holds replicas above the computed requirement, it lowers that hold only after a successful controller pod list, and it counts a live slot-lease holder whose heartbeat row has lapsed as a running replica, so a missed heartbeat cannot shrink the Deployment. When a successful pod list accounts for every counted controller, its pod count is used instead, so a restarted container's old and new controller IDs count as one pod. A controller started with both `APEXLOAD_CONTROLLER_SCALE_OUT=true` and `APEXLOAD_CONTROLLER_AUTOSCALING=true` refuses to start without an in-cluster Kubernetes client and a namespace (`APEXLOAD_K8S_NAMESPACE` or the service-account namespace file), so controller autoscaling runs on Kubernetes only (the Docker Compose HA lab skips its autoscaling scenarios). Missing pod RBAC (the chart grants it) cannot be detected at startup: the pod list then fails at runtime. While the pod client is missing or the pod list fails, the primary retires no standby and keeps its hold. The hold can still rise (a rolling update or an eviction adds pods) but is never lowered, so it can climb toward `maxReplicaCount` until the pod list works again. The primary logs a warning with the error at most once a minute and reports `scale_state.hold_frozen_reason` (`pod_client_unavailable` or `pod_list_failed`) and `scale_state.pod_list_error` in `GET /api/v1/system/controllers`. Any replica answers that request, and only the primary records these two fields. Trust an empty reason only when `scale_state.hold_reason_authoritative` is `true`: the reply came from the primary, and one of its autoscaler ticks recorded the hold state within the last 15 seconds (`scale_state.hold_reason_observed_at` says when). In any other reply (another replica, a new primary before its first tick, or a primary whose ticks have failed for more than 15 seconds) the two fields are empty whatever the hold's state. To read the primary, find the entry in `controllers` with `execution_slot: 0` (its `id` begins with the pod name) and run `kubectl port-forward pod/<that-pod> <local-port>:<controller-http-port>`. The `apexload-controller-active` Service fronts the primary but has no selector, so `kubectl port-forward svc/...` fails on it, and under the chart's default NetworkPolicy only pods in `networkPolicy.ingressNamespace` (and controller pods) can reach it; the controller image has no `curl` or `wget`. Once the RBAC or client is fixed, the next successful pod list releases a hold that has no surplus pods behind it. A hold over surplus pods does not drop to the requirement at once: those pods leave one at a time through the retirement cycle described above, and each Q2 release lowers the hold to one below the pods then running. If the primary cannot read the registry or scale state, it keeps publishing its last complete `desired_replicas` observation for up to 60 seconds; after that the signal disappears and the KEDA query (`ignoreNullValues: "false"`) errors, so the HPA holds the current replica count instead of scaling down.
- **Identical `APEXLOAD_GENERATORS` on every controller:** Every controller computes the generator partition of all slots from its own `APEXLOAD_GENERATORS` (including `{slot}` templates), so the value must be identical on every controller replica. Each controller publishes a hash of it in its instance heartbeat. While live controllers publish different hashes (a ConfigMap rollout in progress, or a per-replica override), each controller logs an error naming the mismatched controllers, and a slot will not take over a generator whose higher execution generation could belong to a live slot with an unverifiable configuration: it drops that generator and reports it as a generator configuration fault (`generator_ownership_faults` on `/api/v1/system/execution-readiness`) until the configurations match again or that slot's lease ends. The hash covers the value exactly as written (after trimming and sorting entries), so keep the same spelling, case and labels everywhere: equivalent but differently written values also count as a mismatch. Finish the rollout promptly; prefer pools and execution targets (stored in the database and seen by every controller) for per-slot generator assignment.
- **Lowering `controller.scaleOut.maxSlots` through Helm:** first drain every worker slot at or above the new maximum (`POST /api/v1/system/controllers/slots/{slot}/drain`) and wait until `GET /api/v1/system/controllers` shows them retired and their pods idle; then lower `controller_scaling.max_slots` to the new maximum (`PUT /api/v1/system/settings` or **Settings → Controllers**); only then run the Helm upgrade. The chart derives the controller ScaledObject's `maxReplicaCount` from `maxSlots` (by default `maxSlots + standbys`), so upgrading first caps the HPA below the replica hold while those slots are still held, and the ReplicaSet removes pods by its own ranking, with no deletion cost, which can include a busy slot holder.
- **One generator on two slots:** A generator configured for slot 0 and a worker slot (through `APEXLOAD_GENERATORS`, a pool or a static execution target) stays with slot 0; the worker slot refuses and excludes it and binds the rest of its generators. If the worker slot had already claimed that generator, slot 0 does not take it from the live worker: it reports it under `generator_ownership_faults` and leaves it unused until the worker's entry is removed. A worker slot's own `dns://` fleet never admits a generator slot 0 keeps, and no `dns://` fleet admits a generator another slot lists by name or address: when slot 0 reaches a generator only through a `dns://` fleet and a worker slot lists it, the worker slot refuses it and slot 0's fleet excludes it, so neither slot uses it until the worker's entry is removed. A worker slot's entry whose host name resolves to several addresses is dropped whole when slot 0 reaches any of them, and the worker slot then uses none of its addresses. A name answered only from a stale cached lookup (its last refresh failed) counts the same, on either side. While a worker slot's controller cannot resolve one of slot 0's generator names (it never resolved, or only a stale cached answer is left), the worker slot's bind fails and only narrows its binding: it adds no generator, since it cannot tell which ones slot 0 reaches. A worker slot that starts during a DNS outage therefore has no generators until slot 0's names resolve again, and it is not admitted either: while a controller is taking a worker slot, this failure keeps the slot recovering with admission closed (no new work) until the names resolve. The controller retries for up to 10 minutes instead of the usual two-minute recovery limit, then steps down so another controller, whose resolver may answer, can take the slot. While it waits it publishes the controller state `recovering` (the Controllers page shows it; a slot being drained shows `draining` instead), so placement and session routing send the slot nothing, the autoscaler counts the slot neither for nor against scaling, and it claims no generator and adopts none of the slot's in-flight runs. A run that cannot be adopted (failover policy `fail`) is held `STOPPING` at once with a reason naming slot 0's unresolved names. A continue-policy run stays `RUNNING` without supervision, so that if the names resolve in time the controller adopts and resumes it as after any failover. About 2 minutes 50 seconds after the controller took the slot (by then every generator has stopped an unsupervised run on its own: a generator keeps the lost controller's term for up to the 30-second lease, keeps an orphaned run for at most 2 minutes, then drains for up to 10 seconds and stops) every such run is held and ends `FAILED` (`ABORTED` when a stop was already in progress before the slot's previous controller was lost), which releases its quota, concurrency and capacity and ends CI and schedule waits. A stop or abort sent while the controller waits is refused with `503` (the controller is not admitted) and is not recorded, so the run still ends `FAILED`. If slot 0's names resolve long enough for one bind of the slot to succeed (recovery's own, or one after a pool or generator metadata change), the controller may have claimed generators and offered runs for adoption, so for the rest of its term it ends no run this way, even while recovery keeps failing: they wait for stop proof or the attestation. A controller that takes the slot after one that held runs this way and was lost (for example its pod was deleted) ends them the same way, timed from when it took the slot, even if its own lookups of slot 0's names fail too. Each controller times the delay from when it took the slot, so while the slot keeps changing hands sooner than that, the runs stay open: a run held at once can be ended with the attestation below, and a continue-policy run, still `RUNNING`, waits until a controller keeps the slot that long or is admitted. A system administrator can also end such a held run earlier with the attestation (`POST /api/v1/tests/{id}/interrupted-stop/resolve`), which the recovering controller accepts for these runs only (on a worker slot, with scale-out on). Runs held for other reasons keep waiting for stop proof or the attestation, which needs an admitted controller; a run under an evacuation journal waits for its own recovery. A run that was granted to the slot but had not started keeps waiting until a controller holding the slot is admitted, however long that takes, because grants do not expire. `?slot=N` readiness then reports `recovering`, `generator_target_bind_failing` and `generator_targets_unresolved_slot0` (how many of slot 0's names do not resolve; authenticated callers also get them in `generator_targets_unresolved_slot0_names`). Fix the name's DNS record, or remove the name from slot 0's configuration. Before a worker slot's `dns://` fleet adds a generator it did not have, slot 0's names are looked up again rather than taken from the cache, so an address that one of them reaches now (a slot 0 pod restarted on a new address) is not added; while one of them does not resolve, the fleet adds nothing. Every controller computes the same drops, so an address reached only through a dropped entry overlaps nothing: another worker slot that lists it binds it (the dropping worker slot excludes it), and one no other slot lists stays available to the dropping worker slot's own `dns://` fleets. A generator that two worker slots' entries still in force reach fails both slots' generator binds. A failing bind keeps the previous binding, narrowed to the current configuration: the generators the slot is no longer configured with (including any slot 0 now keeps) are removed and the current exclusions are added, but nothing is added. Both cases are logged as errors naming the generator (each overlap once a minute) and reported on `/api/v1/system/execution-readiness` (add `?slot=N` for a worker slot): `generator_target_conflicts` counts the conflicts the slot's latest bind found, `generator_target_bind_failing` is set while that bind fails, and `generator_targets_withheld` counts the generators the slot is configured with but does not use because another slot has them. Once the slot is admitted none of these makes readiness fail, so a generator that neither slot uses (a dropped entry's other addresses, or the `dns://` case above) shows only there: after changing pools, execution targets, `APEXLOAD_GENERATORS` or generator DNS, check them on every slot and compare the slot's generator inventory with what it is configured with. Remove the generator from the worker slot's pool, execution target or `APEXLOAD_GENERATORS` entry. With scale-out on and more than one slot, a change that adds a pool member, static execution target address or generator target by a host name that cannot be resolved right now (a DNS failure: no resolver returns addresses) is saved with a warning: it could not be told apart from another slot's generator by address, so it cannot yet be verified to belong to no other slot. The response keeps its usual status (`201` or `200`) and adds a `warnings` list naming those names, the Settings page shows it after the save, and the controller logs it at Warn level. No generator is reached through such a name until it resolves (the controller dials generators by name); once it resolves, every slot's bind compares it by address as described above, so a worker slot's entry that reaches a generator slot 0 has is dropped and one that reaches another worker slot's generator fails both binds. As with any change to generator DNS, check the readiness fields above on every slot once the name resolves, or use an IP address to have it checked when it is saved. A name already saved on the same pool or execution target and slot (including a pool member's generator metadata target) is not reported or refused again. A disabled execution target's addresses count as saved only while it stays disabled: enabling it (or turning it static) checks them as new, because the slot starts binding and dialing them, so a name only the system resolver answers is then refused with `409` and one no resolver answers is saved with a warning. Another slot's name that cannot be resolved is compared by spelling only (fix that slot's DNS entry so the comparison by address works again). A lookup that times out, fails on a temporary DNS error in any search-list query, or reports the name nonexistent is retried with the system resolver, which also reads sources other than DNS (`/etc/hosts`, mDNS, LDAP, a macOS `/etc/resolver` domain): the addresses it returns count when slots are compared, but a change that adds a name only this fallback answered is refused with `409` (the controller would dial it at once, and the answer may lack an address another slot reaches the same generator through; fix DNS or use an IP address, then retry), and a worker slot still treats one of slot 0's names answered this way as unresolved, because the answer may be incomplete. A name that both lookups report as nonexistent resolves to nothing and is accepted; as one of slot 0's names it blocks no worker slot. A name the system resolver cannot look up (it times out or fails) after a nonexistent answer counts as unresolved, not as nonexistent. A search-list query a DNS server refuses does not fail the lookup, so a name can be reported nonexistent while one search domain was not asked. For a generator outside the cluster, write its fully qualified name with a trailing dot (for example `loadgen01.lab.corp.com.:9090`) so it is resolved without the cluster's DNS search list.
- **Reverse generators and `409`:** A reverse-connected generator follows a `409` `wrong_execution_slot` answer to the slot that owns its execution target and keeps retrying it. Any other `409` ends the connector, as before scale-out: `ambiguous_fleet_pool_ownership` (the execution target's generators are in more than one fleet pool) needs an administrator to fix the pools, after which the generator's restart enrolls it. The generator process exits with status 1 in that case: on Kubernetes the pod's restart policy restarts it; on a VM or bare host run it under a supervisor that restarts it on failure (for systemd, `Restart=on-failure` with a `RestartSec=` of a few seconds or more).
- **Disabling scale-out cleanly:** Before rolling controllers with `APEXLOAD_CONTROLLER_SCALE_OUT=false`, set `controller_scaling.max_slots = 1` (`PUT /api/v1/system/settings` or **Settings → Controllers**) and manually drain all worker slots (`POST /api/v1/system/controllers/slots/{slot}/drain` for `slot >= 1`), confirm via `GET /api/v1/system/controllers` that `scale_state.desired_slots == 1` with empty `draining_slots`, `manual_drain_slots`, and `retired_slots`, and zero active worker instances/leases/runs/sessions/targets, and then disable scale-out. Controller startup refuses `APEXLOAD_CONTROLLER_SCALE_OUT=false` while worker-slot state remains active in PostgreSQL.

Rollback expectations:

- A database that a later build created or migrated cannot be opened by an
  earlier build: the earlier build refuses it at startup without changing it
  (for this release's migrations, `database schema version 120 is newer than
  supported version 116`; across the baseline, `100 is newer than 98`).
  Rolling back means starting the earlier build on its own pre-upgrade
  database, or restoring the pre-upgrade backup; data written since the
  backup stays only in the new database.
- No release can be rolled back across a schema version without a restore.
  Back up before upgrading; nothing is backed up automatically.
- Every replica ends on the same release. A rollback always stops every
  replica of the newer release before the restore; see **Rolling back**
  under [Upgrading an existing install to this release](#upgrading-an-existing-install-to-this-release).
- Older binaries may ignore newer optional archive fields. Retained replay reports are the exception: an older binary refuses one a newer build wrote (see "Retained replay reports" above) until the controller is rolled forward.

### Failure Modes And Recovery

| Failure | Detection | Recovery |
| --- | --- | --- |
| Metadata store unavailable | `metadata_store=not_ready`, API mutation errors | Restore database connectivity, then restart or let controller retry |
| Redis/Valkey unreachable | `cache_backend=degraded` (readiness still 200), `redis fanout subscription unavailable` or rate-limit warnings in the controller log | Restore Redis/Valkey; controllers recover on their own. Until then, see [Redis Or Valkey Loss](#redis-or-valkey-loss) for what is refused |
| Redis/Valkey refuses the controller | `cache_backend` with `reason` `authentication_failed` or `tls_failed`: `not_ready` (readiness 503) on a controller that has not reached the cache since it started (so all of them, when they were rolled out during a Redis/Valkey outage), `degraded` on one that had | Fix the password in `APEXLOAD_REDIS_URL` or the TLS setting (`APEXLOAD_REDIS_TLS`, `rediss://`), then restart the controllers |
| Archive root unwritable | `archive_writer=not_ready`, run finalize failures | Fix permissions or storage mount, then rerun affected tests if evidence is incomplete |
| All distributed generators unreachable | `generator_rpc=not_ready`, placement failures | Restore generator pods/services or switch to local execution only for small diagnostics |
| Some generators unreachable | `generator_rpc=degraded` | Drain or replace failing generators; capacity advice reflects available inventory |
| Auth bypass in production | `auth_mode=degraded` | Configure trusted headers or OIDC before exposing shared environments |
| Scheduler has prior errors | `scheduler_state=degraded` | Inspect schedule `last_error`, scenario references, release references, and capacity policy |
| Controller restart during run | Default: run ends `FAILED` ("controller restarted before the run completed"). With `assignment.failover_policy=continue` on HA: the run stays `RUNNING`, `continuity.failovers` records the adoption, and the report gains a *Controller Failover* section | Default: review audit events, generator logs, and archive completeness before promoting results. Continue-policy runs: results are complete; check the failover section's unobserved gap and whether controller-driven shapes (stages, profiles, goals) moved during it. Adoption failures end `FAILED` with a per-generator reason (e.g. `generator predates run adoption`) |

### Operator Checklist

Before promoting an environment:

1. Configure a production metadata store.
2. Configure a durable archive root or object-store mounted path.
3. Set production Auth/RBAC mode.
4. Confirm `/api/v1/system/readiness` is `ready` or only intentionally `degraded`.
5. Confirm `/api/v1/system/inventory` reports expected generator regions and capacities.
6. Run a smoke scenario and verify live metrics, archive manifest, and report download.
7. Keep one controller replica unless HA prerequisites are configured. For HA,
   verify the shared PostgreSQL/Redis/archive backends, active EndpointSlice,
   durable generator state, and failover evidence in
   the AKS README [Integration readiness](../deployments/k8s/aks/README.md#integration-readiness) section.


## SQLite To PostgreSQL Migration Guide

APEX Load supports SQLite for local development and PostgreSQL for shared enterprise deployments. Use this guide when promoting an existing SQLite-backed controller to PostgreSQL.

### Preconditions

- Stop all controllers that write to the SQLite database.
- Back up the SQLite file and archive directory.
- Provision PostgreSQL 16 or newer.
- Set object archive storage before migrating production evidence when possible.
- Run the target controller once against an empty PostgreSQL database in a staging environment to confirm it builds the schema.

### Export

The source must be a SQLite database this release created or opened: one at
the baseline (schema version 100, see [Upgrade And Migration
Policy](#upgrade-and-migration-policy)). A database an earlier build created
cannot be migrated to PostgreSQL with this release, because this release
neither upgrades it nor reads it; it would also refuse a PostgreSQL database
copied from it. Start this build once against the SQLite file
(`APEXLOAD_STORE=sqlite`, `APEXLOAD_DB` pointing at it) to confirm it is at the
baseline: a start that is refused names the cause, and nothing in the file is
changed. Use exactly the build you are migrating to on both sides, so source
and target have the same baseline.

Create a consistent SQLite export:

```bash
sqlite3 "$APEXLOAD_DB" ".backup apexload-migration.sqlite"
sqlite3 apexload-migration.sqlite ".dump" > apexload-migration.sql
```

For large databases, prefer a small migration utility that copies table-by-table with typed inserts instead of replaying raw SQLite DDL. The SQL dialects differ; the important artifact is the data, not the SQLite schema syntax.

### Import Strategy

1. Start with an empty PostgreSQL database.
2. Run the APEX Load controller once with:

```bash
APEXLOAD_STORE=postgres
APEXLOAD_DATABASE_URL=postgres://apexload:***@postgresql:5432/apexload?sslmode=require
```

3. Stop the controller after schema initialization succeeds.
4. Copy data in dependency order:

| Order | Data |
| --- | --- |
| 1 | domains, application repositories, repository categories |
| 2 | projects, applications compatibility rows, releases, folders |
| 3 | scripts, authoring sessions, data pools |
| 4 | scenarios, scenario scripts, schedules |
| 5 | schedule occurrences, approvals, scheduler leases |
| 6 | tests/runs, interval summaries, usage snapshots |
| 7 | run archive records, retention events, audit events |
| 8 | service accounts, service-account roles, settings |

5. Preserve IDs exactly. Existing scripts, scenarios, runs, archive metadata, RBAC grants, and dashboard links depend on stable IDs.
6. Do not copy `schema_migrations`; the target already holds its own baseline row. Step 2 built the target with the same seed rows the source has (the default domain, project, legacy application and release); copy over them by ID instead of inserting duplicates.
7. Start the controller normally. It finds the target at the baseline and runs no DDL. No repair mode or backfill step is needed: both sides have the same schema, and the steps this release runs on every start (release groups for new projects, generator pool pointers, Kubernetes execution targets) cover the copied rows.

### Validation Counts

After import, compare source and target counts for:

- domains
- application repositories
- repository categories
- projects
- releases
- folders
- scripts
- authoring sessions
- data pools and rows
- scenarios and scenario scripts
- schedules, occurrences, and approvals
- tests/runs
- interval summaries
- run archive records and retention events
- audit events
- service accounts and role mappings
- usage snapshots
- settings

Then call:

```bash
curl -fsS "$APEXLOAD_URL/api/v1/system/readiness"
curl -fsS "$APEXLOAD_URL/api/v1/system/inventory"
```

Expected production values include `metadata_store=postgres`, a reachable archive backend, and `cache_backend=redis` for HA.

### Cutover

1. Configure all controllers with the same PostgreSQL URL, shared object archive backend, Redis/Valkey URL, production auth mode, and `APEXLOAD_CONTROLLER_HA=true`. Do not add replicas until PostgreSQL, shared archives, Redis/Valkey coordination, and the execution lease are healthy.
2. Start one controller and verify readiness.
3. Start additional controller replicas with `APEXLOAD_CONTROLLER_HA=true` and identical shared-service settings. See [HA Controller Behavior](ENTERPRISE_PLATFORM_RUNBOOK.md#ha-controller-behavior) for the execution-leader lease contract.
4. Verify scripts, scenarios, schedules, recent runs, reports, archive downloads, service accounts, and audit queries.
5. Keep the SQLite backup until at least one full reporting and retention cycle completes.

### Rollback

Rollback is a service-level decision:

- Stop PostgreSQL-backed controllers.
- Restore the original SQLite file and filesystem archives.
- Start a single SQLite-backed controller.
- Do not run SQLite and PostgreSQL controllers against the same production traffic at the same time.
