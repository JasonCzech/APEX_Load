var e=`# APEX Load Admin Guide

This guide is for APEX Load administrators — the people who onboard users, assign
roles, run the generator fleet, and configure the platform. It focuses on the
administrative surfaces of the dashboard rather than day-to-day test authoring, which
is covered in the [User Guide](APPLICATION_USER_GUIDE.md).

You can see this guide because your account holds an administrative capability. Not
every administrator can do everything below: APEX Load uses fine-grained, scoped
permissions, so a project administrator sees a narrower set of controls than a system
administrator. Where a task needs a specific capability, this guide says so.

Administrative controls are grouped by task:

- **Access** (sidebar) — users, roles, service accounts, and audit & review.
- **Monitoring → Fleet** — generators, pools, capacity, and provisioning.
- **Settings** — runtime configuration, integrations, capacity, scheduling and retention.
- **Access → Security policy** — authentication, feature and import policy, redaction, project secrets and the governance audit.

## Administrator Roles At A Glance

APEX Load ships four assignable roles, from least to most privileged:

- **viewer** — read-only access within its scope.
- **editor** — can author scripts, scenarios, and runs within its scope.
- **project_admin** — can administer users' role bindings within a scope (a project,
  a domain and its child projects, an application repository, or globally), but cannot
  create or delete users or grant system-wide roles.
- **system_admin** — full administrative control: manage all users and bindings, grant
  any role, and manage system settings.

Roles are granted as **scoped bindings**, not as a single global label. A user can be
a \`viewer\` globally, an \`editor\` on one project, and a \`project_admin\` on another —
all at once. This lets you delegate administration without handing out full
system access.

### Delegated Administration

Delegation is deliberately bounded so you can hand out administrative help safely:

- **system_admin** manages all users and bindings and can grant global roles,
  including \`system_admin\`.
- A **project_admin** receives the \`manage_user_bindings\` capability but **not**
  \`manage_users\`. That means they can grant and revoke role bindings inside their own
  scope, but they cannot create users, edit user metadata, disable or enable users,
  grant \`system_admin\`, or create bindings broader than their own scope.
- Scope narrows the reach: a global project admin can manage scoped bindings
  everywhere but cannot grant global roles; a domain project admin manages their
  domain and its child projects; a project project admin manages just their project; a
  repository project admin manages just their application repository.

The practical rule: delegate \`project_admin\` at the narrowest scope that lets someone
do their job, and reserve \`system_admin\` for platform owners.

## The Access Console

Open **Access** from the sidebar. This is the primary administrative console, with
sections for **Users**, **Service accounts**, and **Audit & review** (which includes
audit events, run usage, and access review), plus **Security policy** pages. What you can do here depends on your capabilities — lifecycle
actions such as creating or deleting users require \`manage_users\` (system admin);
binding actions require \`manage_users\` or \`manage_user_bindings\`.

## Managing Users

Human access to APEX Load is controlled by **local user records** plus **role
bindings**. Even when identity comes from single sign-on (OIDC) or an authentication
gateway, a person needs an active local user whose subject matches their authenticated
identity, and their effective roles come from local bindings — not from upstream role
headers. Onboard people before you turn on production access for a team.

From **Access → Users** you can:

- **Create / onboard a user.** Add a local record for the subject your identity
  provider emits (for example, an OIDC subject), with an email and display name.
  Requires \`manage_users\`.
- **Assign roles.** Grant scoped role bindings (see the next section).
- **Disable / enable a user.** Prefer **disabling** over deleting — disabling blocks
  access while preserving the user's record, role history, and audit trail. Re-enable
  at any time. Requires \`manage_users\`.
- **Revoke sessions.** Immediately invalidate a user's active single-sign-on sessions
  (for example, when someone leaves or a device is lost). Existing sessions can no
  longer authenticate after this.
- **Delete a user.** A hard removal — use disabling instead unless you specifically
  need to remove the record. Requires \`manage_users\`.

## Roles And Scoped Bindings

A **binding** ties a role to a scope. When you grant a binding you choose:

- **Role** — \`viewer\`, \`editor\`, \`project_admin\`, or \`system_admin\`.
- **Scope type** — \`global\`, \`domain\`, \`project\`, or \`application_repository\`.
- **Scope** — the specific domain, project, or repository (omit for \`global\`).

Grant the narrowest scope that fits. If someone only works on one project, bind them
as \`editor\` on that project rather than globally. Remove bindings when they are no
longer needed; every grant and revocation is recorded in the audit log.

Use **Access → Roles & access matrix → Role permissions preview** to inspect
operations granted by role bindings in the selected scope. This is not a complete
API authorization check: account status, service-account token scopes, and
route-specific policies can still deny those operations.

## Service Accounts And API Keys

Automation — CI/CD pipelines, the MCP server, reporting exporters, external
integrations — should authenticate as a **service account**, not as a person. Manage
these under **Access → Service accounts**.

- **Create a service account** with the roles and token scopes it needs. APEX Load
  shows the generated **API key exactly once** — copy it immediately and store it in a
  secret manager; only a hash is retained afterward.
- **Rotate a key** when it may be compromised or on a routine schedule. Rotation
  issues a new key (again, shown once) and invalidates the old one.
- **Scope tightly.** A service account must satisfy **both** its RBAC role and its
  token scopes. For example, an account with \`system_admin\` still needs a compatible
  scope such as \`settings:manage\` before it can change system settings. Give each
  automation only the roles and scopes it actually uses.

Note that some sensitive operations — notably writing project secrets — are
intentionally unavailable to service accounts even with broad roles, and require an
authorized human workflow.

## Project secret providers

A read-only provider requires the deployment administrator to supply values through
the configured environment or secret manager; the dashboard cannot create or rotate
values there. Writable providers (an encrypted database keyed by a wrapping key, or
Azure Key Vault) need controller configuration and, for Key Vault, the Secrets Officer
role. Protect and back up wrapping keys; losing them makes encrypted values
unreadable. The environment variables, provider table, and migration steps are
maintained in [Application and Project Secrets](ADMIN_USER_GUIDE.md#application-and-project-secrets).

## Activity, Audit, And Access Review

The **Access → Audit & review** workspace combines the audit log with per-user run-usage
attribution, so you can answer both "who changed what" and "who ran what."

- **Filter** activity by user, timeframe, domain, project, action, actor type,
  resource, or status to investigate a specific change or usage pattern.
- **Export** audit events or user activity as CSV for governance and compliance
  reviews.
- **Access review** surfaces evidence for the scopes you administer, so periodic
  entitlement reviews are grounded in real data rather than guesswork.

Export audit events after significant governance changes (role grants, policy edits)
so you have a durable record.

## Managing The Generator Fleet

APEX Load runs load from **generators** — the worker nodes that host virtual users.
Manage them under **Monitoring → Fleet**. Some actions here require the
\`manage_system\` capability.

The Fleet view surfaces:

- **Generators** — live and persistent generator records with health, region, pool,
  and tags. You can update a generator's target, region, pool, provider, cordon
  state, or tags.
- **Capacity** — aggregated placement capacity and generator health, so you can tell
  whether the fleet can absorb a proposed run.
- **Pools and load zones** — group generators into pools and map them to regions/load
  zones, then target scenarios at the right pool.
- **Project pool quotas** — reserve capacity for specific projects.
- **Alerts** — fleet alerts with acknowledgement state.
- **Provisioning requests** — request additional capacity. When no live cloud or
  Kubernetes provisioner is installed, requests are recorded honestly as
  \`not_configured\` rather than silently doing nothing.

### Generator Lifecycle Controls

When you need to take a generator out of service for maintenance or scaling:

- **Cordon** — exclude a generator from **new** placement while leaving current work
  alone. **Uncordon** returns it to active placement.
- **Drain** — mark a generator as draining so work winds down.
- **Evacuate** — move active distributed runs off a generator. Run it as a dry run
  first (\`dry_run\`) to preview the impact before you apply it.

Because generators run on Kubernetes, pod restart and drain controls are available for
operational maintenance; follow your deployment's Kubernetes restart runbook when
cycling generator pods so in-flight runs are handled cleanly.

## System And Organization Settings

Use the task navigation and destination search in [Settings](#/settings). System-level
writes require the relevant administrative capability. Common destinations include:

- [Controller & runtime](#/settings?setting=platform), [Edition & deployment limits](#/settings?setting=entitlements), and the [Database browser](#/settings?setting=database).
- [Alert & stop policies](#/settings?setting=thresholds), [Metric SLAs](#/settings?setting=metric-slas), [Schedule defaults](#/settings?setting=scheduling), [Notification routes](#/settings?setting=notifications), and [Admin support channel](#/settings?setting=admin-support).
- [Kubernetes clusters](#/settings?setting=clusters), [Generator pools](#/settings?setting=pools), and [Standing allocations](#/settings?setting=allocations).
- [Domains & placement defaults](#/settings?setting=domains), [Projects](#/settings?setting=projects), and [Applications & releases](#/settings?setting=applications).
- [Project limits & quotas](#/settings?setting=limits) and [Archive & HAR retention](#/settings?setting=retention). **Device evidence retention days** (\`archive_retention.device_evidence_retention_days\`, 7 by default) sets how long a run's device screen recordings and screenshots can be downloaded; after it they are refused, and APEX deletes the files, device logs included, from the run archive (hourly check, on disk or in object storage). This happens even when **Retention Enabled** is off. \`-1\` keeps the files as long as the run archive. Only a run under a compliance policy (a compliance class other than \`standard\`) that keeps it longer is exempt; pinned baselines and runs in saved comparisons are not. The first check comes about an hour after an upgraded controller first starts; a later start waits only for the rest of that hour, and at least 5 minutes. Each deletion is in the audit log (\`archive.retention.device_evidence_delete\`). A shorter value deletes older files at the next check, and they cannot be brought back. \`APEXLOAD_ARCHIVE_DEVICE_EVIDENCE_RETENTION_DAYS\` on the controller overrides the setting (\`off\` keeps the files); the Settings page does not show that. **Upgrading to a version that deletes them also deletes the older files of runs you already have**, so before you upgrade raise the value or set that variable to \`off\` if you still need them (see [the upgrade notes](ENTERPRISE_PLATFORM_RUNBOOK.md#upgrading-an-existing-install-to-this-release)). Bucket object versions, backups and downloads are not touched.
- [Access → Authentication](#/access?setting=authentication), [Import credential policy](#/access?setting=imports), and [Project redaction rules](#/access?setting=redaction); project and application secrets are in [Shared assets → Secrets](#/shared-assets?section=secrets).
- [Shared assets → Test data](#/shared-assets?section=test-data) for reusable input rows (data pools) and, in the same list, [project live tables](#/shared-assets?section=test-data&kind=live) for rows runs share and change.

### Metric SLA defaults

[Settings → Metric SLAs](#/settings?setting=metric-slas) holds the deployment's default
metric SLAs: pass/fail limits on route latency and monitored metrics that are judged
when a run ends and shown in its report. They never alert or stop a run; that is what
[Alert & stop policies](#/settings?setting=thresholds) are for. The user guide's
[Metric SLAs](APPLICATION_USER_GUIDE.md#building-a-scenario) section covers what scenario
authors see.

Defaults are deployment-wide. Before adding or tightening one, keep in mind:

- **Every project is judged.** A default applies to any run, in any project, where
  the metric is reported in the default's unit. A run where no attached monitor
  declares or reports it is unaffected: the default is not applicable there. A run
  whose monitor declares the metric but reports nothing is not: see the next point.
- **Thin evidence makes runs Inconclusive.** A default set to **Fail the run** that a
  run declares or reports but cannot judge (too little coverage, a declared metric
  that stayed silent, a monitor cut off by the archive evidence budget) makes that run
  Inconclusive. So does a default that matches too much: more than 256 series for one
  SLA, 2,000 series across a run's SLAs or 200,000 provider points leaves it not
  evaluated, so give a default on a high-cardinality metric a filter. A pipeline gate
  on an Inconclusive run fails: \`apexctl ci run\` exits 3 (\`monitoring_incomplete\`);
  \`apexctl run --api\`, \`wait\` and \`status\` exit 1. Start a
  new default as **Warning only**, read a few run reports, then raise it to fail.
  A scenario's Metric SLAs editor also shows, before any run, whether each default
  applies to that scenario.
- **Pipelines are judged too.** A default can fail a CI run that supplied no
  thresholds of its own, but a default alone never satisfies a pipeline's
  \`require_sla\`.
- **A saved default's family, metric and unit are locked.** To judge a different
  metric, add a new SLA and remove the old one. Its statistic, comparison, limit,
  severity, filters and window can still change.
- **Reusing an id re-attaches old overrides.** Scenarios store their **Override** and
  **Off** choices by the default's id. Removing a default leaves those choices behind
  as "Default removed" rows, which are harmless. A default later created under the
  same id picks them up again. The controller gives a new default a fresh id, so
  this happens only when an API client writes a default with an id it chose.
- **Running and finished runs do not change.** A run's metric SLAs are fixed when it
  starts. An edit here affects runs started afterwards, re-runs included.
- **Route latency SLAs do not apply to distributed runs** until generators probe
  routes themselves; only the controller probes today.

Up to 64 defaults can be stored. The section saves with the page's Save, and
**Reset All Settings to Defaults** clears it along with every other system setting. A change is recorded
in the \`system.settings.update\` audit event with the ids added, changed and removed.
Any project viewer can read the defaults (the scenario editor shows them); changing
them is a system-level settings write.

### Authentication

The **Authentication** settings reflect how identity is proven for your deployment —
one of \`dev\` (local development only), \`local\` (seeded test personas, non-production), \`trusted_headers\` (an upstream gateway forwards
identity), or \`oidc\` (APEX Load handles login and sessions directly). Regardless of
mode, human authorization always resolves through local user records and role
bindings, so onboarding users is a prerequisite for production access.

### Admin support channel

[Settings → Admin support channel](#/settings?setting=admin-support) connects the lower-right **Ask admin** button (and command palette shortcut) to a dedicated Workflows for Microsoft Teams / Power Automate HTTP trigger while retaining scrubbed diagnostic bundles inside APEX Load for \`system_admin\` triage.

- **Mandatory Microsoft Entra bearer authentication.** Unauthenticated workflow triggers are not supported. Every webhook call sends a Microsoft Entra OAuth2 bearer token (\`https://service.flow.microsoft.com/.default\` by default) acquired via **Entra client secret** (sealed at rest with controller envelope key wrapping or read from \`APEXLOAD_*\`) or **AKS Workload Identity** (\`AZURE_FEDERATED_TOKEN_FILE\`).
- **Power Automate trigger configuration.** In Microsoft Teams Workflows / Power Automate, set *Who can trigger the flow?* on *When a Teams webhook request is received* to *Specific users in my tenant*, paste the service principal's **Enterprise Application Object ID** (not the App Registration Client ID) into *Allowed users*, and add the flow author or service principal as a co-owner if required by tenant DLP policy.
- **Bundle-only diagnostics and forced redaction.** Adaptive Cards posted to Microsoft Teams include only operator summary metadata, contact links, and a deep link to **Dashboard base URL** (\`#/settings?setting=admin-support&resourceId=<id>\`). Zero log lines, stack traces, or run error strings are ever sent to Microsoft Teams. Attached diagnostic bundles (\`<= 64 KiB\`) unconditionally scrub project secrets, derived protocol credentials, and script-sourced literal or imported credentials regardless of \`config.log.redact_run_evidence\`, failing closed by withholding run/replay diagnostics if redaction cannot be constructed.
- **Triage inbox and agent policy.** Teams Workflows cards cannot be updated after posting; use the **Support requests** inbox in **Admin support channel** to transition requests across \`open\`, \`acknowledged\`, and \`resolved\`, or run **Retry delivery** if a webhook handoff failed. **Allow AI and MCP agent requests** defaults to off so service accounts and MCP tools cannot contact administrators unless explicitly permitted.

### Database browser

[Settings → Database browser](#/settings?setting=database) is a read-only view of the
controller's own tables, on SQLite or PostgreSQL, for troubleshooting without shell or
database credentials. Tables are grouped by the same product areas as the
[data model](DATA_MODEL.md). Pick a table to page through its rows, filter on an
indexed ID or name column, and open a row to see its full values and follow its links
to related rows.

- **Off by default on servers.** Set \`APEXLOAD_DB_BROWSER_ENABLED=true\` on the
  controller to turn it on. The desktop app has it on; set the variable to \`false\` to
  turn it off there. While it is off, the page says so and the API answers 404.
- **System administrators only.** Service-account API keys are refused.
- **Read only.** There is no editing and no SQL. Change data through the app or the
  API; change the database directly only when a runbook tells you to.
- **Secrets stay on the controller.** Ciphertext, wrapped keys, password and token
  hashes, lease tokens, sealed live-table payloads and \`app_settings\` values that can
  hold credentials show only their size. Values a user typed into a script or a data
  pool, such as a literal password, are shown as stored, as they are to anyone who can
  open that script or pool.
- **Bounded.** Pages hold at most 200 rows, one browse runs at a time per
  controller, and a query that runs past 3 seconds is stopped; on SQLite every other
  request waits while it runs, so filter large tables instead of paging deep.
- **Audited.** The first view of a table by each person in five minutes is recorded
  in the [governance audit](#/access?setting=audit) as \`system.database.browse\`, with
  the filter column but not the filter value. If the audit trail cannot be written,
  the rows are withheld.
- **Schema differences.** The page lists how the database differs from this build's
  schema (an index or trigger dropped by hand, say), as the controller found it at its
  start, even while the browser itself is off. Differences marked repairable are
  re-created by starting the controller once with \`APEXLOAD_SCHEMA_REPAIR=1\` (with a
  login that owns the schema on PostgreSQL); fix the others by hand. See the
  [runbook](ENTERPRISE_PLATFORM_RUNBOOK.md) for what repair mode does.

**Export CSV** saves the open table with its applied filter and order as
\`apexload-<table>-<UTC date>.csv\`: a header row of column names, then the rows.
Values are written in full up to 262,144 characters (256 Ki) per cell; a longer value
ends in \`…[cut at 262,144 characters of N B]\`, where N is its stored size. Hidden cells are written as \`[hidden · N B]\` and binary
cells as \`[binary · N B]\`, so the file holds no more than the page shows. NULL is an
empty cell, so in the file it looks the same as an empty string. A cell that starts
with \`=\`, \`+\`, \`-\` or \`@\` gets a leading \`'\` so a spreadsheet does not run it as a
formula. An export holds at most 50,000 rows (10,000 for a table paged by position)
and 15 MiB. It is read 200 rows at a time and stops after 45 seconds, or sooner if
one 200-row read takes longer than 3 seconds. Past any of these limits nothing is saved
and the page asks you to filter the table to narrow it. While an export runs it holds
the browser's one query slot, so the rest of the page waits for it. Each export is recorded in the governance
audit as \`system.database.export\`, with the table, filter column, order, row count,
size and outcome, but not the filter value; if the audit trail cannot be written,
nothing is exported.

### Orphan audit

Some references between the controller's tables are not enforced by the database. The
orphan audit counts rows whose reference names a row that no longer exists, plus facts
stored twice that must agree. It is read-only and reports each check's count and up to
five sample row IDs. The facts stored twice (checks named \`fact:...\`, all report only):

- A release's project and its application's project.
- A run's capacity booking, from both sides: the run's timeslot is bound to that run,
  and the booking's bound run points back at it.
- A data pool's stored row count and its actual number of rows.
- A scenario schedule occurrence's scenario and project, and those of its schedule.
- An execution plan schedule occurrence's plan and project, and those of its schedule.
- A run's Grafana panel snapshot's project, and the run's project.
- A run's live table's project, and the run's project.

A blank project is the default project on both sides of a comparison.

- **At startup.** Two minutes after the controller starts, the execution leader runs
  the audit once in the background and logs one warning per check that found rows.
  It never delays or blocks startup. Set \`APEXLOAD_ORPHAN_AUDIT_BOOT_DELAY\` to another
  duration, or to \`off\`.
- **On demand.** System administrators read the findings with
  \`GET /api/v1/system/database/orphans\`. Each read is recorded in the
  [governance audit](#/access?setting=audit) as \`system.database.orphan_audit\`; if the
  audit trail cannot be written, the findings are withheld. Service-account keys are
  refused.
- **What counts.** A blank \`project_id\` is the legacy spelling of the default project
  and never counts. Some rows are expected to dangle and are not checked: rows kept
  after their project or run is deleted, and released monitoring leases whose poll was
  pruned.
- **Repair.** \`POST /api/v1/system/database/orphans/repair\` with a check name
  (\`table.column\`) applies that reference's recorded policy: delete the orphaned rows or
  clear the reference. It is a dry run unless the body sets \`"dry_run": false\`, changes
  at most one batch per call in one transaction, is recorded in the
  [governance audit](#/access?setting=audit) as \`system.database.orphan_repair\`, and
  refuses service-account keys. Deleting a live table also deletes its journal and
  finalization; clearing a pointer also advances the row's revision. A generator's pool
  pointer can be cleared only after its \`fleet_pool_members.pool_id\` rows are repaired,
  because startup copies the member row back into the pointer. References whose rows hold user work, history or track
  of external resources are report only; fix those by hand.

### Governance

Policy is grouped by task: [Schedule defaults](#/settings?setting=scheduling),
[Import credential policy](#/access?setting=imports), [Roles & access matrix](#/access?setting=roles),
and [Governance audit](#/access?setting=audit). Use these to set the
guardrails that keep self-service safe — for example, requiring review before certain
imports or runs proceed.

## Governance And Approvals

APEX Load can require sign-off before sensitive work proceeds. As an administrator you
review and act on these gates:

- **Execution plan approvals** — gated plans wait for an approver before they run.
  Review and approve or reject plan gates from the plan's approvals view.
- **Schedule approvals** — scheduled occurrences can require approval before they
  fire; approve or reject pending occurrences.
- **Assisted-authoring governance** — AI-assisted drafts cannot become reusable
  scripts on their own. They enter a review queue and must pass structural validation,
  diff review, replay evidence, and explicit approval. The provider allow-list and
  redaction posture are policy-controlled and default to a deterministic local
  provider; external LLM integration is off unless explicitly enabled.
- **External-runner gating** — drafts that require an external runner (for example, a
  Java Vuser JVM runner) may complete authoring review and library approval, but test
  launch remains blocked until the matching runtime capability and capacity are
  available. Combined Java drafts specifically require the generator capability
  \`java_vuser_persistent_lifecycle_v1\` and
  \`java_vuser_session_frame_token_v1\`. A qualified local or loopback-sidecar
  runner that advertises both capabilities keeps one JVM and one \`Actions\`
  instance alive per VUser across \`init\`, repeated \`action\` calls, and \`end\`.
  Windows Job Object containment and narrowly delegated Linux cgroups can
  qualify; the stock non-privileged Helm, Kustomize, and Compose sidecars are
  legacy \`full_lifecycle\` only. This keeps runtime availability separate from
  import-fidelity review.
- **Capacity reservations** — reservations start pending and require approval before
  they bind capacity to a run.

## Licensing And Entitlements

The [Edition & deployment limits](#/settings?setting=entitlements) view
is a read-only projection of what the deployment is entitled to and how much is being
used:

- **Edition** and configured limits (for example, maximum concurrent tests, service
  accounts, and projects).
- **Enabled protocol bundles** — which protocols this deployment can drive.
- **Usage** — deployment-wide and per-project consumption against the projection.

Entitlements report status; they are a visibility and planning aid rather than a hard
licensing enforcement engine. Use them to see edition, enabled protocols, and where
usage is approaching a configured limit.

## Operational Runbooks

Monitoring → Overview → Readiness & Services always shows the Kubernetes API,
configured metadata store (PostgreSQL or SQLite), and configured cache backend
(Redis, Valkey, or in-memory) with their current probe status and latency.
Kubernetes API or RBAC loss is reported as degraded without taking the
controller out of service; a configured PostgreSQL or Redis/Valkey outage
blocks production readiness.

For Kubernetes installs, restart controls are enabled by default for
\`system_admin\` users. Restart the controller from Monitoring → Overview →
Control Plane. Open Monitoring → Fleet → Generators → View details to restart
the generator StatefulSet or an individual generator pod. Every action still
requires an operational reason and exact target confirmation and is audit
recorded.

For deeper operational procedures beyond the dashboard, consult the in-repository
runbooks, including the Auth/RBAC operations runbook (user administration, break-glass
recovery, service accounts, and audit export), the enterprise generator fleet and
autoscaling models, the Kubernetes restart controls, and the enterprise data-platform
operations runbook. These live alongside this guide in the project documentation.

## Administrator Best Practices

- **Onboard first.** Create local users before enabling production OIDC or gateway
  access for a team, and confirm each person's effective access before they rely on it.
- **Disable, don't delete.** Disabling preserves audit history; reserve deletion for
  records you genuinely need to remove.
- **Delegate narrowly.** Grant \`project_admin\` at the smallest scope that works, and
  keep \`system_admin\` to platform owners.
- **Automate with service accounts.** Never share human credentials with pipelines;
  scope each service account to only the roles and token scopes it needs, and rotate
  keys on a schedule.
- **Keep the fleet healthy.** Cordon and drain before maintenance, dry-run evacuations,
  and watch fleet alerts and capacity before approving large runs.
- **Review regularly.** Use access review and audit export to run periodic entitlement
  reviews, and export audit events after major governance changes.

## In-App Operational References

Start with [Choose an installation](../deployments/README.md) for the environment-specific setup steps.

- [Identity and access operations](AUTH_RBAC_OPERATIONS_RUNBOOK.md)
- [Backup, restore, retention and recovery](ENTERPRISE_PLATFORM_RUNBOOK.md)
- [Deployment and HA architecture](ENTERPRISE_PLATFORM_RUNBOOK.md)
- [Cluster connections](CLUSTERS_AND_CLOUD.md#cluster-connections--host-resource-allocation)
- [Generator restart controls](CLUSTERS_AND_CLOUD.md#kubernetes-restart-controls)
- [SQLite to PostgreSQL migration](ENTERPRISE_PLATFORM_RUNBOOK.md#sqlite-to-postgresql-migration-guide)
- [Telemetry configuration](OBSERVABILITY_INTEGRATIONS.md#opentelemetry-tracing)
- [Support escalation template](HELP_CENTER.md#prepare-a-support-request)

For upgrades, record the current build, review the deployment release notes and storage compatibility, back up metadata and archives, verify a restore in an isolated environment, and follow your deployment's rollout/rollback procedure. Recheck identity, generator readiness and one small test after rollout. The runbooks above describe deployment-specific requirements; do not assume a database rollback is safe after a schema migration.

## Script and scenario application/release assignments

In the Scripts or Scenarios library, open an item's **More** menu and choose
**Change application/releases…**. Select an application and any existing releases
in the current project, then apply. Selecting **Unassigned (clear assignment)**
removes both the application and releases. An application can also be assigned
without any releases.

Select several local items to use the same action in the selection toolbar.
Bulk changes replace each item's complete assignment. The dialog previews the
replacement, skips unchanged items, and reports individual failures. Retry only
retries failed items. If another operator has changed an assignment, reload the
conflicting assignment and review it before applying again.

The **Assigned application/releases** column and assignment filters describe
editable library metadata. **Run releases** describes historical run associations.
Archived releases can remain assigned but cannot be newly assigned or selected
for a new launch. Repository browsing includes assigned items before their first
run and distinguishes assignments from run history.

Script changes require \`manage_scripts\`; scenario changes require \`manage_tests\`.
Assignments remain independent between a scenario and its scripts. They do not
change script definitions, scenario groups, existing runs, or saved schedules.
New and cloned assets begin unassigned.

For a new launch, the scenario's application is suggested. If it is unassigned,
explicitly assigned scripts suggest an application only when they agree. Assigned
releases are labeled in the release selector. Choose a release explicitly for
each fresh launch or new schedule, even when only one is assigned. You may choose
another application or release; changing application clears the pending release.
Restoring a saved draft preserves its chosen release.

The replacement API uses an assignment revision to reject stale writes. See the
[generated API specification](swagger.yaml) and
[endpoint catalog](api-endpoint-catalog.json) for the request and response contracts.
API and CLI execution clients retain their existing placement rules.

## Application and Project Secrets

APEX Load stores scripts with \`{{secret.NAME}}\` references. Application secrets
are shared by scripts assigned to one application and override same-name project
secrets. Managed runs use their selected application; direct script actions use
the script's library assignment. Rotation affects new executions while active
runs retain their pinned values. Secret values are
managed separately and are never returned by the Secrets APIs, written
into script JSON, archives, logs, fingerprints, or distributed script caches.

A secret can also carry **bound values**: named, non-secret values such as the
user name that belongs to a password. They are stored next to the secret (on the
encrypted record, or on the managed metadata row for Azure Key Vault and AWS
Secrets Manager) but are not encrypted, are listed in clear, and are not masked
in run evidence. Credential-looking names are refused. Editors can set and change
bound values; rotating the value stays with project administrators. Secrets that
only exist in the read-only environment provider cannot carry bound values.

### Storage providers

The controller supports an encrypted database for new values and two external
providers for reading and rotating values that administrators provision there:

| Provider | Configuration | Persistence |
|---|---|---|
| Encrypted database | Configure \`APEXLOAD_WRAPPING_MASTER_KEY\` (local AES key), a versioned Azure Key Vault key in \`APEXLOAD_WRAPPING_KEY_VAULT_KEY_ID\`, or an AWS KMS key in \`APEXLOAD_WRAPPING_KMS_KEY_ID\`. Set at most one of the Key Vault and KMS ids; setting both is a startup error. To rotate, roll out twice on every controller (see the Enterprise Platform Runbook, Operating run continuity): first keep the old key active and set the new key as the previous key in one of \`APEXLOAD_WRAPPING_PREVIOUS_MASTER_KEY\`, \`APEXLOAD_WRAPPING_PREVIOUS_KEY_VAULT_KEY_ID\` or \`APEXLOAD_WRAPPING_PREVIOUS_KMS_KEY_ID\` (at most one previous key may be configured; more than one is a configuration error); check that the \`metadata_store\` readiness of every controller is \`ready\`, not \`degraded\` with \`wrapping_key_previous_unrecorded\`, \`wrapping_key_unverified\`, \`wrapping_key_canary_set_full\` or \`wrapping_key_rebind_set\`, then make the new key active with the old key as the previous key. Keep the old key configured as previous for as long as data it sealed exists: there is no rewrap tool. | Encrypted value records in the configured SQLite/PostgreSQL store. |
| Azure Key Vault | Set \`APEXLOAD_AZURE_KEY_VAULT_WRITE_ENABLED=true\` and \`APEXLOAD_AZURE_KEY_VAULT_URL\`; use workload/managed identity. | Values in Key Vault; managed logical-name metadata in the APEX Load database. |
| AWS Secrets Manager | Set \`APEXLOAD_AWS_SECRETS_MANAGER_WRITE_ENABLED=true\` and \`APEXLOAD_AWS_SECRETS_MANAGER_REGION\`; use an IAM role or another supported AWS credential source. | Values in Secrets Manager; managed logical-name metadata in the APEX Load database. |

Application secrets use separate encrypted database records or a separate logical
namespace in Azure Key Vault, AWS Secrets Manager, and the read-only environment
provider. Deleting an application removes its database records. The deletion API
reports names and providers of external values that an administrator must remove.
When an external provider is configured, the deletion response also marks
cleanup as required and supplies the deterministic prefix even if no logical
names were indexed before deletion.
Provision an external application value under the binding derived by
\`engine.ProjectSecretBindingName(storage.ApplicationSecretScopeID(applicationID), name)\`;
for the read-only environment provider, use
\`engine.ProjectSecretEnvironmentName(storage.ApplicationSecretScopeID(applicationID), name)\`.
These helpers keep application bindings separate from project bindings.

The \`APEXLOAD_WRAPPING_*\` key settings are shared with encrypted Bruno source
artifacts. A writable encrypted database Project Secrets store requires one of
them for native imports and retained source artifacts after Bruno Runner retirement.

The legacy read-only Key Vault resolver uses
\`APEXLOAD_AZURE_KEY_VAULT_ALLOWED_SECRETS\`. An allowlisted project binding is
reserved for that vault even while the remote value is unavailable, so creating
a database secret with the same name cannot silently shadow it. Secret status
reports a readable legacy vault value as a read-only project secret.

Generate a local wrapping key with:

\`\`\`bash
openssl rand -base64 32
\`\`\`

Keep that key stable, backed up, and available to every controller replica.
Losing or changing it makes existing encrypted database values unreadable.
Inject it through a Kubernetes Secret, secret manager, or protected process
environment; do not put production key material in values files or source
control.

For Azure Key Vault, grant the controller identity \`Key Vault Secrets Officer\`.
Generators do not need write permission. The provided AKS Terraform grants the
controller that role and retains \`Key Vault Secrets User\` for generators.

### Import migration policy

File, archive, and collection imports preserve literal values from the source
artifact directly in the converted DSL without scrubbing or forced secret
tokenization, except where vendor ciphertext lacks plaintext in the source
(such as LoadRunner \`lr_unmask\`, \`lr_decrypt\`, \`EncryptedValue\`, or
\`ProxyPasswordIsEncrypted=true\`). Operators can optionally bind credentials to
\`{{secret.NAME}}\` project secrets during import review or later in the script
editor.

One-click migration of source credentials into new project secrets during import
review is controlled by
\`system_settings.script_imports.allow_source_secret_migration\`. It defaults to
\`false\` and only a system administrator can enable it. Enabling the policy does
not bypass project authorization: a project or system administrator must still
explicitly select migration for an import.

Imports create missing logical names only and never replace an existing project
secret. Unrecoverable vendor ciphertext remains deferred for explicit secret
configuration when required by the active protocol or proxy mode.

### Imported script credentials and runtime redaction

Script reads, authoring projections, saves, and library exports return and
accept the unredacted DSL directly. Editors can inspect and update request
targets, headers, bodies, parameters, data sources, proxy mode and proxy
settings, TLS versions, and protocol configuration on imported scripts without
transport-pinning locks. Live HTTP proxy and browser recordings likewise keep
captured traffic unredacted by default unless \`scrub_sensitive\` is enabled on
the recording profile (**Scrub sensitive credentials and headers in recorded script**)
or via **Scrub sensitive credentials and headers** when starting a proxy or
browser recording.

During interactive replay, debugging, shakeout, and load test execution, the
runtime always hides values resolved through \`{{secret.NAME}}\` from logs,
protocol traces, failure samples, snapshots, reports, and run archives.
Literal credentials present in the DSL are not secrets: they are redacted from
run evidence only when the script (or a scenario or group override) turns on
\`log.redact_run_evidence\`, which is off by default, and the interactive
debugger shows them either way. Moving literal credentials into
\`{{secret.NAME}}\` project secrets is the way to keep them hidden everywhere,
and is recommended when you want centralized secret rotation or separation
between script authors and secret administrators. See
[Parameters, data & secrets](APPLICATION_USER_GUIDE.md#parameterizing-and-data).

#### Saved debug run evidence at rest

When an editor clicks **Save run** on a finished debugger run (single-user or multi-VUser) of a stored script, the controller stores a persistent snapshot in \`script_debug_runs\` for 90 days (up to 20 saved runs per script across both modes; expired rows are pruned by the leader janitor):

- **What single-user saves contain:** Single-user saved runs persist what the debugger displayed, including runtime values and request/response evidence, while values bound from project or application secrets (\`{{secret.NAME}}\`) remain masked. The script body, variable values in client context, and override values are never stored (revision/hash, seed variable names, and override paths only).
- **What multi-VUser saves contain:** Multi-VUser (\`concurrency\`) saved runs persist the run configuration header, the aggregate summary (bounded to 1 MiB), retained sampled-VUser events, failure records (prioritizing up to 32 failure records), and retained engine logs re-scrubbed at save time with the session's redaction configuration. Raw HAR archives and full unsampled logs remain available only from live session export while the session stays in controller memory.
- **Evidence cap:** \`APEXLOAD_DEBUG_SAVED_RUN_MAX_BYTES\` defaults to 4 MiB (\`4194304\` bytes) with a 16 MiB ceiling (\`16777216\` bytes). Single-user saves trim media and oldest passing detail before failed events; multi-VUser saves drop sampled passing events first, then info/debug logs, then non-sample failures, before error/warn logs and sample failure events.
- **Access control and auditing:** Only project editors and project/system administrators can save (\`POST /api/v1/script-debug/sessions/{session_id}/save\`), read saved evidence (\`/evidence\`), export JSON/CSV (\`/export\`), or delete saved runs. Project viewers can list runs and inspect viewer-safe headers/summaries only — evidence payloads, client context, single-user error messages, and targets are withheld. Save (\`script_debug.run.save\`), single-user \`/evidence\` reads and saved-run exports (\`script_debug.run.evidence_read\`), and deletes (\`script_debug.run.delete\`) are recorded in the audit log.

### Distributed execution

The controller resolves only the logical names referenced by the selected
script and sends a bounded, memory-only bundle to generators that advertise the
secret-bundle capability. Delivery requires authenticated TLS: mTLS, or TLS
combined with the configured gRPC bearer token.

Production deployments must configure:

- \`APEXLOAD_GRPC_TLS_CERT\`
- \`APEXLOAD_GRPC_TLS_KEY\`
- \`APEXLOAD_GRPC_TLS_CA\`
- \`APEXLOAD_GRPC_AUTH_TOKEN\` when client authentication is not provided by mTLS

The Helm, AKS, and on-prem production manifests mount TLS identities and share
the bearer token through \`apexload-data-platform\`. They deliberately do not
enable Key Vault writes in generator pods.

Scripts may still be saved when the selected fleet is legacy or insecure. A
secret-bearing launch then fails closed with provisioning guidance; secret
values are not downgraded to plaintext transport.

### Project deletion

Deleting a project removes its encrypted database secret records. Azure Key
Vault and AWS Secrets Manager values are retained by design. The deletion
response identifies indexed logical names, their providers, and the
deterministic project binding prefix for finding values that were provisioned
externally but never indexed. This also applies to the legacy read-only Key
Vault allowlist.
`;export{e as default};