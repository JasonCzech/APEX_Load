# Auth and RBAC Operations Runbook

This runbook covers the self-hosted operational paths for APEX Load auth, RBAC, service accounts, audit evidence, and emergency access recovery.

## Supported Production Modes

APEX Load supports four auth modes:

- `dev`: local development bypass. Production posture (`APEXLOAD_ENV=production` or `APEXLOAD_REQUIRE_AUTH=true`) rejects this mode. Use [Break-Glass Recovery](#break-glass-recovery) for production lockouts.
- `local`: fixed-credential, database-backed test personas for non-production browser and packaged desktop testing.
- `trusted_headers`: production mode for an upstream gateway that owns browser sign-in and forwards identity or role headers.
- `oidc`: native APEX Load OIDC login, callback, signed local session, logout, and claim mapping.

Recommended default:

- Use `trusted_headers` when Microsoft Entra ID, SAML, or another identity gateway already protects the ingress.
- Use `oidc` with `auth.provider = "entra"` for native Microsoft sign-in and directory grants. Use the Generic OIDC preset for a different OIDC provider.
- Use `local` only on non-production controllers when persona switching and authorization testing are required. The controller rejects it whenever production posture is enabled.
- Production controllers (`APEXLOAD_ENV=production` or `APEXLOAD_REQUIRE_AUTH=true`) reject `auth.mode = dev` both at startup and through the settings API; use the procedures in [Break-Glass Recovery](#break-glass-recovery) for emergency access recovery.

## Microsoft Entra ID

For a new production deployment, register a single-tenant Web application.
Register `https://<host>/api/v1/auth/callback` and
`https://<host>/?signed_out=1` as redirect URLs. Configure security-group
object IDs in the ID token and optionally define application roles. Use the
transitive security-group mode for consistent Graph and token behavior. This
deployment supports sign-out initiated from APEX Load.

Set the controller environment or the equivalent `auth.entra` Helm values.

| Variable | Value |
| --- | --- |
| `APEXLOAD_ENTRA_TENANT_ID` | Microsoft Entra tenant GUID |
| `APEXLOAD_ENTRA_CLIENT_ID` | Web application's client GUID |
| `APEXLOAD_ENTRA_REDIRECT_URL` | Registered controller callback |
| `APEXLOAD_ENTRA_LOGOUT_URL` | Registered HTTPS sign-out return URL |
| `APEXLOAD_ENTRA_CLIENT_SECRET` | Client secret, from the controller Secret |
| `APEXLOAD_AUTH_SESSION_SECRET` | Shared signing secret of at least 32 bytes |
| `APEXLOAD_ENTRA_CLOUD` | Optional `public`, `usgov` for GCC High, or `china` |
| `APEXLOAD_ENTRA_ADMIN_GROUP_ID` | Optional security group GUID for the initial administrator mapping |

With Kustomize, supply an `apexload-entra-auth` ConfigMap for non-secret values
and a Secret with the same name for credentials. The production base manifests
and their HA overlays share these references. The initial seed runs once.
Check Access → Directory mappings and confirm sign-in with two administrators.
With just-in-time provisioning enabled, a mapped user with an effective grant
can register through Microsoft sign-in. For direct onboarding, use the user's
object ID in the configured tenant and assign their initial role bindings.

With Graph disabled, use security group object IDs and exact app-role values.
Directory changes take effect at the next verified login or when directory
evidence expires, up to the configured application session length. APEX Load
mapping and account changes apply independently. For Graph, configure a
tenant-bound application credential, then enable it in Authentication. Grant
admin consent for `User.ReadBasic.All` and `GroupMember.Read.All` for membership
sync. `GroupMember.Read.All` also covers the group picker. To use the user picker,
grant `User.Read.All` in place of `User.ReadBasic.All`. [Membership permissions](https://learn.microsoft.com/en-us/graph/api/directoryobject-getmembergroups?view=graph-rest-1.0#group-memberships-for-a-user) · [Group picker permissions](https://learn.microsoft.com/en-us/graph/api/group-list?view=graph-rest-1.0#permissions) · [User picker permissions](https://learn.microsoft.com/en-us/graph/api/user-list?view=graph-rest-1.0#permissions)
For AKS Workload Identity, configure the Graph application client ID and
configure the controller's federated token and credential.

Sign-in starts are rate limited per client IP (`APEXLOAD_OIDC_LOGIN_RATE_LIMIT_PER_MINUTE`,
default 30). Behind an ingress, list the ingress or proxy addresses in
`auth.trusted_proxy_cidrs` so the limit keys on the client address the proxy
forwards in `X-Forwarded-For`; otherwise every user shares the proxy's single
bucket. Over HTTPS the Entra cookies use the `__Host-` prefix, so the first
deployment of that change signs Entra users in again once.

Before migrating an existing deployment, back up the database, verify a
break-glass service-account key with `system:read`, `settings:manage`,
`service_accounts:manage`, and `audit:read` scopes, and
drain old replicas. Switch the provider explicitly. Link legacy subjects using
the verified tenant object ID and the legacy subject. Verify reachable
administrators before re-enabling ingress. To recover, restore the previous
provider with a [break-glass API key](#path-a-pre-provisioned-system_admin-api-key-preferred-zero-downtime)
or use [offline recovery](#path-b-offline-recovery-for-an-entra-deployment) when
administrator credentials are unavailable. For a binary rollback to an earlier
schema, [restore the matching database backup](#path-c-database-backup-restoration).


## Local Test Login

Select **Local Test Login** in [Access → Authentication](#/access?setting=authentication), save, and restart the controller. The landing page then accepts these seeded identities:

| Credential | Initial access |
| --- | --- |
| `admin/admin` | Global `system_admin` |
| `domainadmin/domainadmin` | Global `viewer`; `project_admin` for Default Domain |
| `user/user` | Global `viewer`; viewer for the default domain, repository, and project |
| `dev/dev` | Global `viewer`; editor for the default domain, repository, and project |

Use [Access](#/access) to disable identities or alter their bindings; startup seeding does not overwrite those edits. Add more domain bindings to make `domainadmin` responsible for a domain list. Deleting a fixture recreates it on the next Local Test Login startup. Every controller startup while Local Test Login is active invalidates all of its sessions, so the next dashboard load returns to the persona login even if the browser still has an old cookie. Logout for any persona, including `dev`, requires the CSRF token returned by `/api/v1/auth/me`, deletes the persisted session, clears the browser cookie or desktop capability binding, and returns to the persona login.

## Generic OIDC Bootstrap Checklist

Before switching to Generic OIDC, follow these steps. For Microsoft Entra ID,
use the [Entra registration and configuration steps](#microsoft-entra-id).

1. Register the APEX Load dashboard as an OIDC client in the identity provider.
2. Register the callback URL exactly as served by the controller, usually `https://apexload.example.com/api/v1/auth/callback`.
3. Set the client secret in the environment variable named by `auth.client_secret_env_var`, default `APEXLOAD_OIDC_CLIENT_SECRET`.
4. Set a strong session-signing secret in the environment variable named by `auth.session_secret_env_var`, default `APEXLOAD_AUTH_SESSION_SECRET`.
5. Configure `issuer_url`, `client_id`, `redirect_url`, scopes, and claim names in [Access → Authentication](#/access?setting=authentication).
6. Open [Access → Authentication](#/access?setting=authentication) and confirm the Auth Diagnostics checks pass.

The Generic OIDC preset supplies provider defaults. Enter the issuer URL,
client ID, and callback URL for your deployment.

## Trusted Header Gateway Contract

For `trusted_headers`, the authenticating gateway must strip any inbound spoofed auth headers before adding its trusted values.

### Trusted-proxy gate (defense-in-depth)

Stripping at the gateway is necessary but not sufficient: if the controller port is ever reachable
directly (a port-forward, a NetworkPolicy gap, an SSRF pivot), a client can forge `X-Auth-Request-User`.
Configure a trusted-proxy gate so identity headers are honored only from the real ingress:

- `auth.trusted_proxy_cidrs`: list of CIDRs (or bare IPs) the request's immediate peer (`RemoteAddr`)
  must fall within — typically your ingress/proxy pod CIDR. `X-Forwarded-For` is intentionally NOT
  trusted for this check (it is client-controlled).
- `auth.trusted_proxy_secret_env_var`: name of an environment variable holding a shared secret; the
  gateway must inject it as the `X-APEXLoad-Proxy-Secret` header (compared in constant time).

Configure at least one. **In production (`APEXLOAD_ENV=production`) the controller refuses to start in
`trusted_headers` mode unless a gate is configured.** In non-production it starts with a loud warning.
Auth Diagnostics shows a `Trusted Proxy Gate` check (pass / warn / fail).

Default required headers:

- `X-Auth-Request-User`: stable subject identifier.
- `X-APEXLoad-Roles`: comma or pipe separated global roles. Used only for first-admin bootstrap while the local user table is empty.
- `X-APEXLoad-Project-Roles`: semicolon separated project assignments, for example `checkout=viewer|editor;governance=project_admin`. Used only for first-admin bootstrap while the local user table is empty.

Optional identity headers:

- `X-Auth-Request-Name`
- `X-Auth-Request-Email`

**RBAC ownership (important):** APEX Load owns identity and RBAC as the source of truth once any
user exists. The forwarded role headers (`X-APEXLoad-Roles`, `X-APEXLoad-Project-Roles`) are only
honored to bootstrap the very first administrator while the user table is empty. After that, each
request's subject (`X-Auth-Request-User`) is matched to a local APEX Load user record, and that
user's roles are derived from APEX Load's **local role bindings** — the role headers are no longer
consulted for onboarded users. In other words, the gateway authenticates *who* the user is; APEX
Load decides *what* they may do. A subject with no local user record (after bootstrap) is rejected
as "not onboarded", so provision users and bindings in [Access](#/access) before relying on the
gateway. APEX Load also owns service-account principals for automation. Provide at least one role
header so first-admin bootstrap can succeed.

## Local User And Role Binding Model

After bootstrap, APEX Load uses persisted direct role bindings for human users
in `trusted_headers` and Generic OIDC modes. With Microsoft Entra ID, APEX Load
combines direct role bindings with current directory grants from security-group
and app-role mappings. Domain and application-repository grants extend to
current and future child projects.

Operational rules:

- Onboard users from [Access](#/access) or `POST /api/v1/auth/users/onboard`, which creates the user and initial bindings atomically.
- In Entra mode, a previously unknown identity can sign in with a current mapped grant when just-in-time provisioning is enabled. Direct onboarding creates a tenant and object ID-bound user and assigns direct grants.
- Generic OIDC and trusted-header users need a local user record after first-administrator bootstrap.
- Disabled users and revoked OIDC session epochs are rejected by `/api/v1/auth/me` and protected routes.
- Scoped admins can see users with direct or directory grants in their manageable scopes. Edit direct grants on the user and directory-derived grants through Directory mappings.
- Binding scopes must already exist; nonexistent project, domain, or application-repository scopes are rejected.

SCIM provisioning, time-bound grants, custom roles, and short-lived client-credentials tokens remain outside the current RBAC model.

## First-Administrator Bootstrap

For Entra, prefer seeding the first administrator group mapping with
`APEXLOAD_ENTRA_ADMIN_GROUP_ID`. To grant the first administrator on an empty
production database without a directory mapping, set
`APEXLOAD_ALLOW_BOOTSTRAP_ADMIN=true` and set
`APEXLOAD_BOOTSTRAP_SUBJECT` to the intended administrator's user object GUID
in the configured tenant. The pinned user must sign in successfully through
Entra. Disable the bootstrap setting after confirming administrator access.

Generic OIDC and trusted-header bootstrap depend on the environment:

- **Non-production** (`APEXLOAD_ENV` unset/not `production`): the first authenticated subject on an
  empty store is admitted with the roles the gateway/IdP asserts (convenient for local/staging
  first-run).
- **Production** (`APEXLOAD_ENV=production`): empty-store bootstrap is **disabled by default** — a
  subject with no local user record is rejected as "not onboarded". This prevents anyone who can reach
  the controller directly (e.g. a header-spoofing client if the gateway is misconfigured) from
  asserting `system_admin` against a fresh store. To bootstrap the first admin in production:
  - Set `APEXLOAD_ALLOW_BOOTSTRAP_ADMIN=true` to enable it.
  - Optionally set `APEXLOAD_BOOTSTRAP_SUBJECT=<exact subject>` to pin who may bootstrap (strongly
    recommended — only that subject is admitted).
  - The grant is **deterministic** (a fixed global `system_admin`, *not* the asserted roles),
    **persisted** (the user + binding are written so the window closes after the first request), and
    **audited** (`auth.bootstrap.admin_granted`).
  - Once the first admin exists, **unset `APEXLOAD_ALLOW_BOOTSTRAP_ADMIN`** and manage all further
    users/roles in [Access](#/access). (Alternatively, seed the first admin directly in the database
    and never enable bootstrap.)

## Local Dev Admin/User Preview

When the controller reports `auth.mode = dev`, the dashboard sidebar shows a dev-only Admin/User segmented control:

- `Admin` is the default and preserves local development bypass behavior.
- `User` sends `X-APEXLoad-Dev-View: user` and the active project id as `X-APEXLoad-Dev-Project-ID`.
- User preview simulates subject `dev-user` with global `viewer` and active-project `editor` roles.
- User preview keeps script, scenario, run, replay, and application authoring controls available for the active project while hiding system administration and project-governance controls.
- Backend RBAC still enforces protected APIs in User preview, returning normal `403` responses for admin-only operations.

The preview headers are ignored when auth mode is `local`, `trusted_headers`, or `oidc`; identity and RBAC then come from the configured local session, gateway, or OIDC session.

## Break-Glass Recovery

Use break-glass only when normal browser administrator sign-in is unavailable because of IdP, gateway, claim, or secret misconfiguration.

**Do not set `auth.mode` to `dev` (or `local`) via the API, Helm values, or database rows while `APEXLOAD_ENV=production` or `APEXLOAD_REQUIRE_AUTH=true`.** Production posture strictly rejects auth-bypass modes in `validateAuthSettings` and at controller startup, so writing `dev` into a production controller's settings store will either be refused with `400` or cause controller pods to crash-loop on boot.

Use one of these production recovery paths.

### Path A: Pre-provisioned `system_admin` API key (preferred, zero-downtime)

Service-account API keys remain active in `oidc` and `trusted_headers` modes even when human IdP or gateway login is broken. Keep a dedicated break-glass `system_admin` service-account key sealed in your operator secret vault ahead of time.

1. Retrieve the vaulted `system_admin` API key with `system:read`, `settings:manage`, `service_accounts:manage`, and `audit:read`. Connect over an operator-restricted network path.
2. Authenticate with `Authorization: Bearer <key>` (or `X-APEXLoad-API-Key: <key>`). Read the current provider with `GET /api/v1/system/settings`. To restore the provider, send `PUT /api/v1/system/settings` with the returned `ETag` in `If-Match` or the `revision` value as `expected_revision` in the body. In Entra mode, inspect directory mappings under `/api/v1/auth/directory-mappings`, or use `POST /api/v1/auth/users/onboard` with the verified tenant object ID and an initial global `system_admin` binding. Inspect existing accounts through `GET /api/v1/auth/users` and re-enable an administrator through `POST /api/v1/auth/users/{id}/enable` when appropriate.
3. Verify normal administrator sign-in. From that browser session, open Auth Diagnostics and confirm the production mode (`oidc` or `trusted_headers`) is ready.
4. Rotate the break-glass service-account key immediately after recovery, re-seal the new key in the vault, and export audit events (`GET /api/v1/auth/audit-events/export`).

### Path B: Offline recovery for an Entra deployment

Use the controller binary for the deployed database schema. The command connects
directly to the existing SQLite or PostgreSQL database. It opens no listener and
runs no migrations. It preserves application data, user bindings, directory
mappings, and the one-time seed marker. Each successful recovery retires the
previous Entra sessions and writes an `auth.entra.offline_recovery` audit event.

1. Disconnect public ingress, stop every controller replica, and back up the
   current database. For Kubernetes, run the command from an operator-controlled
   maintenance environment using the installed controller image and the existing
   PVC or database Secret references.
2. Set `APEXLOAD_ENV=production` and explicitly select `APEXLOAD_STORE`. For
   SQLite, set `APEXLOAD_STORE=sqlite` and `APEXLOAD_DB` to the absolute path of
   the existing database file. For PostgreSQL, set `APEXLOAD_STORE=postgres` and
   supply the existing `APEXLOAD_DATABASE_URL` through the deployment's secret
   mechanism.
3. In a private operator directory, run:

   ```sh
   controller recover-auth --controllers-stopped --incident INC-1234 \
     --key-file ./apexload-recovery.key
   ```

   The controller image already uses `/usr/local/bin/app` as its entrypoint.
   For a Kubernetes maintenance Job, pass these container arguments and mount
   a writable, operator-only recovery volume at `/recovery` for UID 65532:

   ```yaml
   args: [recover-auth, --controllers-stopped, --incident, INC-1234, --key-file, /recovery/apexload-recovery.key]
   ```

   The command verifies `--controllers-stopped`: it refuses to run while any
   controller still holds an unexpired scheduler or execution lease. Leases
   expire within 30 seconds of a replica stopping, so wait and retry if it
   reports a live replica.

   The command creates a new owner-only file and prints the account ID, expiry,
   and auth generation. The key expires after one hour and has the four scopes
   in Path A. Its plaintext appears only in the key file. If the command cannot
   confirm the database commit, it retains the key file. Check the audit event
   and key before retrying. Retrieve a Kubernetes key through the private volume
   without printing it to container logs.

   If missing Entra secrets or invalid settings prevent production startup,
   pass `--auth-settings ./recovery-auth.json`. The file contains the replacement
   `auth` object itself, using secret environment variable names. Supply the
   replacement secrets to both the maintenance command and the controller.
   Use corrected Entra settings or an explicitly configured production OIDC or
   trusted-header provider. The command validates the provider and commits the
   settings change, temporary account, generation and audit together.
   Before restarting Kubernetes replicas, repair any required Secret references
   for the chosen provider. In Helm, `auth.entra.enabled=false` removes the Entra
   Secret references when the replacement uses a legacy provider. The production
   Kustomize deployments use optional Entra Secret references. Restore the Secret
   and its keys when recovering to Entra.
4. Start one production controller on the operator-restricted network path.
   Use the key to restore normal administrator access as in Path A. The
   recovery key cannot create, rotate or edit a service account that would
   outlive its own one-hour expiry (the API returns `403`), so rotate or
   re-create the break-glass key from a restored administrator session. It can
   still disable a compromised key: an update that only sets `active` to `false`
   is allowed. Verify two
   independent administrator sign-ins, then delete the temporary service account
   and remove the key file. Restart the remaining replicas and verify readiness
   before restoring public ingress.

### Path C: Database backup restoration

Use a known-good database backup with working administrator access when the
active database is unavailable or a binary rollback requires an earlier schema.

1. Disconnect public ingress, stop all controller replicas, and retain a
   separate backup of the current database. Restoring an earlier backup
   reverts writes made after that backup.
2. Restore the known-good database using the deployment's database restore
   procedure. If reverting controller binaries, use a backup compatible with
   the selected binary.
3. Restore the corresponding authentication environment and Secret
   references, including any Entra seed settings. Verify that the restored
   provider and credentials match the selected backup.
4. Start one controller with production authentication and keep it on an
   operator-restricted network path. Verify readiness and administrator sign-in
   through the restored provider or verify the restored break-glass key.
5. Start the remaining controllers and confirm their readiness. Verify two
   administrator sign-ins before re-enabling public ingress.
6. Record the incident and export available audit events from
   [Access → Governance audit](#/access?setting=audit).

## Service Accounts

Service accounts are APEX Load-owned automation principals. Create one per automation workflow instead of sharing user credentials.

Operational guidance:

- Assign the narrowest global and project roles that the automation needs.
- Assign token scopes as a second boundary. Use `automation:*` only for broad CI controllers; prefer narrower scopes such as `results:read`, `tests:run`, `scripts:write`, `system:read`, `settings:manage`, `deployments:manage`, `service_accounts:manage`, or `audit:read` for single-purpose jobs. Ordinary deployment maintenance-lease keys use `deployments:manage`; they do not need `settings:manage`. The exceptional active-test override uses a separate, expiring service account with both `deployments:manage` and the exact `deployments:override-active-tests` scope; wildcard scopes do not satisfy that conditional override check.
- Set an expiration date for temporary or vendor-owned automation.
- Use the rotation interval to make key-age review visible in [Access](#/access).
- Copy the API key immediately; it is returned only at creation or rotation time.
- Rotate keys after staff changes, CI secret exposure, or periodic policy windows.
- Disable stale accounts before deletion when you need a reversible pause.
- Use `last_used_at`, `expires_at`, `key_rotated_at`, and `rotation_due_at` in [Access](#/access) to identify inactive, expired, or overdue automation principals.

API-key requests must satisfy both RBAC roles and token scope. For example, a key with `system_admin` but only `results:read` is still rejected from system settings APIs because the token scope does not cover `system:read` or `settings:manage`.

`apexctl` can authenticate to secured controllers with either explicit flags or environment variables:

- `--api-key <key>` or `APEXLOAD_API_KEY=<key>` sends `X-APEXLoad-API-Key`.
- `--bearer-token <token>` or `APEXLOAD_BEARER_TOKEN=<token>` sends `Authorization: Bearer <token>`.
- `--api-key` takes precedence over bearer-token auth when both are set.

These flags are supported by `run`, `status`, `wait`, `record browser`, and `github` controller-backed commands.

## Audit Evidence

APEX Load records governance events for settings changes, project administration, service-account lifecycle actions, auth session lifecycle events, and core test control actions.

Useful API paths:

- `GET /api/v1/auth/audit-events`: filtered JSON feed.
- `GET /api/v1/auth/audit-events/export`: filtered CSV export.

Common filters:

- `action=auth.service_account.rotate`
- `actor_type=service_account`
- `status=failure`
- `project_id=<project-id>`
- `resource_type=system_settings`

Dashboard path:

1. Open **Access → Governance audit** (`#/access?setting=audit`).
2. Use the Audit Filters.
3. Click Export CSV to download the currently filtered evidence set.

Keep exported audit CSV files with the external incident, change, or release record when auth or RBAC configuration changes are part of the work.

## Common Recovery Checks

- Missing OIDC secret: confirm `APEXLOAD_OIDC_CLIENT_SECRET` or the configured secret env var is present on the controller pod.
- Invalid session secret: rotate `APEXLOAD_AUTH_SESSION_SECRET` only during a planned session invalidation window.
- Issuer discovery failure: confirm controller egress to the issuer. Verify the tenant ID and selected Microsoft cloud in Entra mode. Confirm the configured `issuer_url` in Generic OIDC mode.
- Missing trusted-header identity: open the dashboard through the protected ingress, not the raw controller origin.
- Missing RBAC roles: inspect direct and directory grants in [Access](#/access). For directory grants, verify the mapped group object ID or exact app-role value and check directory evidence freshness.
