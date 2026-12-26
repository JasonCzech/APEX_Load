# APEX Load API User Guide

This guide is for engineers and operators who want to automate APEX Load from CI/CD, external release systems, or integration scripts. It focuses on workflow guidance for the public REST and WebSocket API served by the controller.

For the exhaustive, current route inventory, use the dashboard [API Reference](#/swagger). Those views are generated from the controller route catalog; this repository guide is hand-maintained prose for common automation flows and operational context.

Last reviewed against `pkg/api/server.go`, `pkg/api/route_catalog.go`, and the generated endpoint catalog for the September 24, 2026 documentation update; the execution-plan runtime override rules were reviewed against `pkg/api/execution_plan_runtime_secrets.go` on November 14, 2026. Behavioral corrections also reference the HTTP protocol and execution-plan orchestrator.

### Reference Coverage

The generated OpenAPI document is authoritative for registered HTTP methods, paths, path/query/header parameter names and basic types, deprecation flags, authentication alternatives, route-level access requirements, request media/top-level serializable fields, and handler-declared response statuses/media. Semantic validation rules, conditional requirements, and some dynamic representations remain defined by handlers and workflow-specific guides. API Reference filters are navigation aids, not authorization sources. The controller's runtime RBAC and service-account scope checks always decide access.

Use the references together:

- **Swagger**: every registered REST route plus inferred query/header, request-body, response, media, and access contracts; explicit maintained schemas override inference.
- **API Reference filters**: category, search, and optional filtering by the current principal's effective operations.
- **API Workflows**: request examples, behavioral contracts, limitations, and operational workflows.
- **DSL references**: [DSL action reference](DSL_ACTION_REFERENCE.md) and [JSON Schema](dsl.schema.json) for script payloads.

## Base URL

The controller serves API endpoints under:

```text
http://<controller-host>:8080/api/v1
```

Local dashboard development normally proxies `/api` from `http://localhost:4000` to the controller. Direct API clients should use the controller origin.

Health checks:

```bash
curl http://localhost:8080/api/v1/system/health
curl http://localhost:8080/api/v1/system/readiness
```

## Controller Startup Compatibility

Some enterprise TLS intermediaries still present certificate chains that require compatibility behavior in newer Go runtimes.

The controller applies TLS compatibility defaults automatically outside production. In production (`APEXLOAD_ENV=production` or `prod`) they are skipped unless you opt in:

```bash
APEXLOAD_ENV=production APEXLOAD_ENABLE_TLS_COMPAT=true go run ./cmd/controller
```

`APEXLOAD_ENABLE_TLS_COMPAT` therefore only matters when `APEXLOAD_ENV` is `production` or `prod`. When applied, the controller appends any missing `GODEBUG` tokens:

- `x509negativeserial=1`
- `tlsmlkem=0`
- `tlssecpmlkem=0`

To disable the defaults in any environment:

```bash
APEXLOAD_DISABLE_TLS_COMPAT=true go run ./cmd/controller
```

`APEXLOAD_DISABLE_DEV_TLS_COMPAT` is accepted as an alias for `APEXLOAD_DISABLE_TLS_COMPAT`.

If `APEXLOAD_ENV=production|prod` or `APEXLOAD_REQUIRE_AUTH` enables production posture, the persisted `auth.mode` setting must not be `dev`, `disabled`, or `local`; the controller rejects that combination at startup. Use `oidc` or `trusted_headers` in production environments. (There is no `APEXLOAD_AUTH_MODE` environment variable — the mode is a stored system setting.)

## Authentication

APEX Load supports four auth modes:

- `dev`: local development bypass. Do not use for shared environments.
- `local`: non-production Local Test Login with database-backed personas and sessions lasting up to 12 hours within the current controller process.
- `trusted_headers`: an upstream gateway authenticates the user and forwards trusted identity headers.
- `oidc`: APEX Load handles OIDC login, callback, signed session, and logout.

For human users, OIDC, trusted headers, or Local Test Login prove identity, but APEX Load access is controlled by local user records and local role bindings. After bootstrap, an upstream-authenticated human principal must have an active local user whose `subject` matches the authenticated subject. Human effective roles come from `UserRoleBinding` rows, not from upstream role headers. Service accounts keep their existing key-based behavior.

Local Test Login is selected in [Access → Authentication](#/access?setting=authentication) and takes effect after restart. It seeds `admin/admin` (system administrator), `domainadmin/domainadmin` (Default Domain administrator), `user/user` (read-only default workspace), and `dev/dev` (default workspace editor). Changes to fixture active state and role bindings in Access are preserved. Passwords are stored only as bcrypt hashes, and browser session tokens are stored only as SHA-256 hashes. Every controller startup while Local Test Login is active invalidates existing local sessions, so a restarted application opens at the persona login instead of silently restoring the previous persona. Logging out any persona, including `dev`, clears the current session and returns to the same login. These fixed credentials are deliberately rejected under production posture.

Service-account automation can authenticate with either header:

```bash
Authorization: Bearer <api-key>
X-APEXLoad-API-Key: <api-key>
```

Service-account requests must satisfy both RBAC role checks and token scopes. For example, a service account with `system_admin` still needs a compatible scope such as `settings:manage` before it can update system settings.

The OpenAPI security alternatives also describe the signed `apexload_auth_session` cookie used by hosted OIDC sessions. Trusted identity headers are deployment-specific and therefore remain documented in the auth runbook instead of being modeled as a portable client-side OpenAPI credential. Mutating OIDC-session requests may additionally require the CSRF token surfaced by `/api/v1/auth/me`.

The MCP server under `mcp/` also uses service-account authentication by default. Configure `APEXLOAD_API_KEY` or `APEXLOAD_BEARER_TOKEN` for AI-agent and CI/CD automation rather than relying on local dev preview headers.

Dashboard operators with access management permission can onboard users, assign scoped roles, review user activity, and manage scoped API keys from **Access**. `manage_users` is the system-admin-only lifecycle operation for creating users, editing user metadata, and enabling or disabling access. `manage_user_bindings` allows delegated admins to view the local user directory and manage role bindings inside their permitted scope. APEX Load returns created or rotated service-account keys once and then retains only the hash.

Useful auth endpoints:

- `GET /api/v1/auth/me` — Current principal, effective roles, and CSRF token for OIDC sessions
- `GET /api/v1/auth/effective-access` — Effective access for the caller
- `GET /api/v1/auth/diagnostics` — Authentication diagnostics
- `GET /api/v1/auth/users` — List local users
- `POST /api/v1/auth/users` — Create a local user
- `POST /api/v1/auth/users/onboard` — Onboard a user with a role binding
- `POST /api/v1/auth/users/{id}/bindings` — Create a role binding
- `POST /api/v1/auth/users/{id}/disable` — Disable a user
- `GET /api/v1/auth/service-accounts` — List service accounts
- `POST /api/v1/auth/service-accounts` — Create a service account (key returned once)
- `POST /api/v1/auth/service-accounts/{id}/rotate` — Rotate a service-account key
- `POST /api/v1/auth/ci/github/exchange` — GitHub Actions OIDC token exchange
- `GET /api/v1/auth/audit-events` — List audit events
- `GET /api/v1/auth/user-activity` — User activity

### Human User Administration

Create a local user record for the subject emitted by OIDC or the trusted-header gateway:

```bash
curl -X POST http://localhost:8080/api/v1/auth/users \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "subject": "oidc|00u123",
    "email": "maya@example.com",
    "display_name": "Maya Chen",
    "active": true
  }'
```

Assign roles with explicit scopes. Omit `scope_id` for `global`; provide a domain, project, or application repository id for narrower scopes.

```bash
curl -X POST http://localhost:8080/api/v1/auth/users/usr_123/bindings \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "scope_type": "project",
    "scope_id": "project-1",
    "role": "project_admin"
  }'
```

Supported roles remain `viewer`, `editor`, `project_admin`, and `system_admin`. Delegated administration is scoped: system admins can manage all users and bindings; global project admins can manage scoped bindings but cannot grant global roles; domain project admins can manage domain and child-project bindings inside their domain; project admins can manage bindings for their project only; repository project admins can manage bindings for their repository only. Delegated admins receive `manage_user_bindings`, not `manage_users`, so they cannot create users, edit user metadata, disable users, enable users, grant `system_admin`, or create bindings broader than their own scope.

Disable users instead of deleting them:

```bash
curl -X POST http://localhost:8080/api/v1/auth/users/usr_123/disable \
  -H "Authorization: Bearer $APEXLOAD_API_KEY"
```

Disabling preserves user records, role history, and audit events. Re-enable with `POST /api/v1/auth/users/{id}/enable`.

### User Activity And Audit Filters

User activity combines audit events with per-user run usage attribution for newly attributed runs. Older runs without attribution are reported under an `unattributed` usage bucket.

```bash
curl "http://localhost:8080/api/v1/auth/user-activity?actor_subject=oidc%7C00u123&created_after=2026-05-01T00:00:00Z&domain_id=default&project_id=project-1" \
  -H "Authorization: Bearer $APEXLOAD_API_KEY"
```

`/api/v1/auth/user-activity` and `/api/v1/auth/audit-events` support `actor_subject`, `created_after`, `created_before`, `domain_id`, `project_id`, `action`, `actor_type`, `resource_type`, `resource_id`, `status`, `limit`, and `offset`. Use the matching `/export` endpoints for CSV output.

## Request Conventions

- JSON requests should send `Content-Type: application/json`.
- JSON responses use `Content-Type: application/json`.
- Error responses use the shape `{"error":"message"}` and standard HTTP status codes.
- Generated Swagger entries use exact handler-declared statuses where they can be derived and broad response classes only as a fallback for dynamic paths.
- Most list endpoints accept scoping query parameters such as `project_id`, `application_id`, and `release_id`.
- Download/export endpoints may return JSON, CSV, HTML, ZIP, or binary artifacts depending on the endpoint and query parameters.

Common status codes:

| Status | Meaning |
| --- | --- |
| `200` | Request succeeded. |
| `201` | Resource created. |
| `202` | Long-running operation accepted. |
| `400` | Invalid request body or query parameter. |
| `401` | Authentication required or token invalid. |
| `403` | Authenticated but not allowed by RBAC or token scope. |
| `404` | Resource not found. |
| `409` | Conflict, such as scheduling or governance conflicts. |
| `500` | Controller-side failure. |

## Dev Preview Headers

In local `dev` auth mode, the dashboard can simulate Admin or project editor User views. API clients can use the same preview headers for local checks:

```text
X-APEXLoad-Dev-View: admin|user
X-APEXLoad-Dev-Project-ID: <project-id>
```

These headers are honored only when the controller auth mode is `dev`. They are ignored in `local`, `trusted_headers`, and `oidc` modes.
`user` mode uses global viewer access plus active-project editor access, so local checks match the common script/scenario authoring persona without granting system administration.

## Core Workflows

### 1. Discover Domain, Repository, Project, And Release Scope

```bash
curl -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  http://localhost:8080/api/v1/domains

curl -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  http://localhost:8080/api/v1/domains/default/application-repository/categories

curl -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  "http://localhost:8080/api/v1/projects?domain_id=default&category_id=uncategorized"

curl -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  "http://localhost:8080/api/v1/projects/project-1/releases"
```

APEX Load now organizes work as `Domain > Application Repository > Category > Project > Release`. Projects remain the execution and governance boundary, and the older application-scoped endpoints continue to work as compatibility aliases for clients that still organize releases by application.

### 2. Create Or Import A Script

Create a JSON DSL script:

```bash
curl -X POST http://localhost:8080/api/v1/scripts \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d @script.json
```

Validate or replay before saving:

```bash
curl -X POST http://localhost:8080/api/v1/scripts/validate \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d @script.json
```

Start a unified replay session for a draft script:

```bash
curl -X POST http://localhost:8080/api/v1/scripts/replay/sessions \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "script": {
      "name": "Checkout Debug",
      "version": "1.0.0",
      "protocol": "http",
      "config": { "base_url": "https://example.com" },
      "actions": [{ "name": "Open", "type": "GET", "method": "GET", "target": "/" }]
    },
    "start_paused": true,
    "log_level": "debug",
    "breakpoints": [{ "phase": "action", "action_index": 0 }],
    "ignore_think_time": true
  }'
```

The optional `runtime_overrides` object is a session runtime override row (the dashboard's **Session runtime overrides**), accepted on every replay, debug and browser replay start route. It applies to an execution-only copy of the script for that session and never changes the script. Without `override_fields` it is a v1 row whose sections replace the script's; with a non-empty `override_fields` only the listed paths apply. The [runtime override rows reference](RUNTIME_SETTINGS_PARITY.md#runtime-override-rows) has the path grammar and rules, and `GET /api/v1/dsl/config-catalog?scope=debug` lists the paths a session row may set.

- The explicit start fields win over it: `iterations`, `ignore_think_time` and `continue_on_error` override what the row sets for those settings. `log_level` on the start body filters the session's own log; the row's `log.level` sets the script's VUser logging. Pacing is skipped in single-VUser debug replay.
- A credential typed into it is resolved as a secret for that session only; a reserved `{{secret.APEX_RUNTIME_OVERRIDE_*}}` reference is refused.
- On a stored-script start without a `script` body, the controller applies the row to the saved script, so imported credentials and a Java VUser approval stay valid. For an approved Java VUser script, a row that changes the classpath, JDK, VM parameters or actions, or moves it into thread mode, is refused with 400; apply those changes in the script and re-approve it.
- `expected_content_revision`, on a stored-script start without a `script` body, is the stored revision the client shows. If the stored script has changed since, the start answers 409 `debug_script_revision_changed` instead of running content the client never saw.
- The row is decoded strictly: an unknown or misplaced key inside it is refused with 400 `invalid runtime_overrides: ...` instead of being dropped, because a listed path whose value was dropped would clear the script's setting. The rest of the start body stays tolerant of unknown keys. A row may list at most 1,000 `override_fields` paths.

Stored scripts use `POST /api/v1/scripts/{id}/replay/sessions` with the same payload minus `script` unless overriding the draft definition. The response includes `preflight` readiness checks and a `session` object with `mode`, `runtime_profile`, lifecycle state, logs, events, and final report. `POST /api/v1/scripts/debug/sessions` (and `POST /api/v1/scripts/{id}/debug/sessions`) are also registered and behave as compatibility wrappers over the same session engine; prefer the `replay/sessions` start routes. Browser replay start routes (`/api/v1/scripts/browser-replay/sessions`) remain for browser replay canary sessions. Replay sessions are protocol-agnostic; browser scripts include screenshots, DOM, console, network, Core Web Vitals, and HTML evidence when captured.

Replay control endpoints (`/api/v1/replay/sessions/...` is canonical; the identical `/api/v1/script-debug/sessions/...` routes are registered but marked deprecated in `swagger.yaml`):

```bash
curl -X POST http://localhost:8080/api/v1/replay/sessions/$SESSION_ID/step \
  -H "Authorization: Bearer $APEXLOAD_API_KEY"

curl -X PATCH http://localhost:8080/api/v1/replay/sessions/$SESSION_ID/breakpoints \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"breakpoints":[{"phase":"action","action_index":2}]}'

curl "http://localhost:8080/api/v1/replay/sessions/$SESSION_ID/export?format=log" \
  -H "Authorization: Bearer $APEXLOAD_API_KEY"
```

`view_scripts` can read and export replay sessions. `manage_scripts` is required to start sessions, pause, resume, step, stop, or update breakpoints. WebSocket messages include stable `event_id` values and use session lifecycle, action lifecycle (`action_started`, `action_completed`, `action_failed`), compatibility `replay_event`, and final report events with `replay_session_id`, `session`, and optional `event`, `action`, or `report` fields.

Import endpoints (per-importer `support-matrix` GET routes and further importers are listed in [api-endpoint-catalog.json](api-endpoint-catalog.json)):

- `POST /api/v1/scripts/import/openapi` — OpenAPI / Swagger (also `/commit`)
- `POST /api/v1/scripts/import/postman` — Postman collection (also `/validate`, `/save`)
- `POST /api/v1/scripts/import/bruno/inspect` — Inspect a Bruno bundle, then `POST .../bruno/commit`. Plaintext request, `.env`, and active environment values in the bundle are preserved directly in the converted DSL. A candidate an earlier import saved carries `existing_script`; send `update_targets` to update those scripts as a new version, and `header_repairs` to fix invalid headers (a repair with `omitted: true` is a non-credential header already left out: `trim` puts it back, `remove` keeps it out). Each candidate's `parameterization` lists its suggestions, such as a trace or message ID to generate each iteration; send the chosen IDs per candidate in `parameterization_selections`. An input the source leaves unset takes a `shared_values` value for every user, or an `input_bindings` entry: a project secret (`{"mode": "secret", "secret": "NAME"}`), a data pool column (`{"mode": "data", "alias", "column"}`, read as `{{data.alias.column}}`), or a generated value (`{"mode": "generated", "generator": "uuid" | "timestamp" | "digits", "digits"}`). Saved scripts record the choice in `metadata.import.inputs`, and a re-import's inspection returns it as `previous_inputs`. Each `result.environments` entry carries `values` for the unset inputs it defines (including `.env` and `secret: true` entries, excluding only disabled entries). The inspection lists `skipped_files` (the first 100; `skipped_file_count` counts all) and `kept_headers`, and counts `converted_hooks` and `unconverted_hooks` in `capabilities`. The commit response lists `unconfigured_secret_names` for any optional `{{secret.*}}` bindings still needing values
- `POST /api/v1/scripts/import/har` — HAR traffic (Salesforce traffic is auto-detected)
- `POST /api/v1/scripts/import/wsdl` — WSDL / SOAP
- `POST /api/v1/scripts/import/asyncapi` — AsyncAPI (also `/commit`, `/commit-batch`)
- `POST /api/v1/scripts/import/jmeter` — JMeter test plan (also `/validate`, `/save`)
- `POST /api/v1/scripts/import/k6` — k6 script
- `POST /api/v1/scripts/import/cloudtest` — Akamai CloudTest export
- `POST /api/v1/scripts/import/enterprise-script-archive` — LoadRunner-style script archive (also `/validate`, `/save`). Steps whose URL path matches a background request pattern (by default the Salesforce Mobile SDK's `connect/proxy/app-analytics-logging`, `nebulaLogger` and `analyticsEvent`) are sent as background requests, outside transaction times; the form field `background_requests` (a JSON array of URL path patterns, `[]` for none) replaces the defaults
- `POST /api/v1/scripts/import/recorder` — Recorder export
- `POST /api/v1/scripts/import/github` — Import a script from GitHub
- `POST /api/v1/scripts/import/{id}/device-app/upload`: store a mobile app (`.apk` or `.ipa`, at most 256 MiB) for a device script. Send it as the multipart field `file` with `?project_id=`. Copy `file_name`, `storage_ref`, `sha256` and `size_bytes` from the answer to the script's `config.appium.app.file`; runs of that script send the app to the BrowserStack or Kobiton account it names. A run with `script_shakeout: true` stays `PENDING` while its app is uploaded, with a `pending_reason` that starts with `waiting for the app upload`, and then starts on its own; a failed upload leaves it in `SHAKEOUT_REVIEW`. A replay or an editor calibration whose app is not uploaded within about two minutes answers `503` with `Retry-After`: the upload goes on, so send the request again. It answers `422` when the script's own settings or its stored file are the reason, and `502` when the provider refuses the app. The Kubernetes ingress we ship refuses request bodies over 64 MB (`nginx.ingress.kubernetes.io/proxy-body-size`): raise it to upload larger apps through it.

#### Shared HTTP import finalization

Postman, JMeter HTTP samplers, OpenAPI, WSDL-generated SOAP requests, the constrained k6 HTTP subset, and sample/HAR request families now converge on a shared effective-request, credential, review, and DSL-finalization pipeline. Source-specific parsing and inheritance remain in each importer. Ordered headers, runtime capability bounds, structured body projection, credential requirements, recursive binding readiness, durable gates, and final validation use the shared contract.

The four conversion dispositions are:

| Disposition | API behavior |
| --- | --- |
| `executable_exact` | Supported wire behavior is preserved. Runtime preflight still verifies deployed values for valid secret/file/data references. |
| `executable_bounded` | A native runtime ceiling was applied with a stable diagnostic; replay remains safe. |
| `blocked_draft` | The valid draft may be reviewed and saved, but replay, debug, scenario materialization, and launch fail before transport until the affected behavior or missing binding is repaired and its durable gate is removed. |
| `rejected` | No valid draft exists, so conversion fails without returning a runnable script. |

These names are shared review semantics, not new required fields on every legacy response. Existing routes, request fields, response compatibility fields, merge behavior, and status-code contracts remain in place; older envelopes may surface the result through `preflight`, diagnostics, review sections, and action metadata. Finding acknowledgement can permit commit where that workflow already supports acknowledgement, but cannot make an execution-blocked draft runnable.

Literal values in URL components, ordered headers, typed auth, JSON, XML, forms, multipart, and GraphQL are preserved directly in the converted DSL without scrubbing or forced secret tokenization (except where vendor ciphertext lacks plaintext in the source or an input value is absent). Operators and API clients can optionally bind credentials to `{{secret.NAME}}` project secrets during review or authoring; when an inspection response supplies optional `import_session_id` and `expires_at`, clients may commit through that session or post the reviewed script directly. Missing configured project-secret values are checked dynamically at execution rather than written as permanent import findings. Values resolved through `{{secret.*}}` bindings are always hidden in replay, debug, and load-test outputs and logs. Literal credentials in the DSL are not secrets: they are redacted from replay and load-test evidence only when `config.log.redact_run_evidence` is on (off by default), and the interactive debugger shows them as the script holds them.

Archive-backed WSDL, DevWeb, and Enterprise Script Archive imports accept regular files only and enforce bounded entry count, per-entry and total expanded size, path depth, and compression ratio. Traversal, absolute/drive paths, links/devices, invalid UTF-8 or control characters, names with leading or trailing whitespace, case/NFC/separator collisions, size mismatches, excessive compression ratios, and decompression bombs are rejected before source-root selection. See the [Web/API Execution Support Matrix](PROTOCOL_SUPPORT.md#shared-request-import-pipeline) for the per-importer tested disposition matrix.

Enterprise Script Archive requests are multipart form uploads. Choose a `.zip` in the dashboard, or choose or drop an unpacked VuGen script folder containing exactly one `.usr` project file in the drop zone. A folder upload sends each file under a `file:<percent-encoded-relative-path>` multipart field (for example, `file:Demo%2FAction.c`); omit the `file` ZIP field when sending a folder. The server validates paths and sizes, builds a temporary ZIP, and runs the same converter. Common option fields are `name`, `base_url`, `include_assertions`, `preserve_transactions`, `migration_block_statuses`, `expire_draft`, and `salesforce_native`. Draft expiration is disabled by default; set `expire_draft=true` to apply the 30-minute save-capability lifetime and receive `import_draft_expires_at` in the response. The deprecated `allow_java_vuser_runner` field is still accepted for compatibility but has no effect. Every LoadRunner Java archive produces one combined `java_vuser` draft: `script` and the sole item in `scripts` describe the same draft, and HTTP, JDBC, JMS, SOAP, LoadRunner utility calls, and custom Java are not split into native lanes. Java responses use `import_mode: "external_runner_required"` with `runner_requirement: "java_vuser_jvm_runner"`; launch requires an enabled runner advertising both `java_vuser_persistent_lifecycle_v1` and `java_vuser_session_frame_token_v1`. A qualified local or loopback-sidecar runner that advertises both capabilities keeps one JVM and one `Actions` instance alive per VUser across `init`, repeated `action` iterations, and `end`, preserving Java fields and saved LoadRunner parameters for that lifecycle. Windows Job Object containment or a narrowly delegated Linux cgroup can qualify; the stock non-privileged Helm, Kustomize, and Compose sidecars remain legacy `full_lifecycle` only.

A complete Java external-runner draft is review-required, not fidelity-loss blocked. Save it as one authoring session and approve it through the normal authoring workflow. Approval may place the draft in the script library, but test launch remains blocked until a governed Java runner advertises the required capability and capacity. The draft's classpath starts with an `apexload-script-classes.jar` entry for the script's own classes. `POST /api/v1/scripts/import/{id}/java-compile` compiles the reviewed `.java` files on the operator's Java runner and returns a jar binding for that entry (with its `compiled_from` source manifest digest); alternatively attach a compiled jar, or provision the `Actions` class and its reviewed third-party dependencies on the runner classpath. See [Compiling the script source](PROTOCOL_SUPPORT.md#compiling-the-script-source).

The import response uses the shared import review envelope: `script`/`scripts`, `warnings`, `stats`, `review_sections`, `repair_suggestions`, `source_review`, `fidelity_report`, `detected_protocol`, `protocol_compat_report`, `review_artifact`, `trueclient2_compat_report`, and `parameterization`. `detected_protocol.mode` and `protocol_compat_report.import_mode` may be `review_then_executable`, `review_only`, or `external_runner_required`. SAP GUI archives are preserved as `sap_gui` external-runner drafts for a Windows SAP GUI runner. TruClient 2 Web archives now produce executable browser drafts with replay, object-identification, runtime, and optional browser-to-HTTP review sections.

#### Runtime settings catalog

`GET /api/v1/dsl/config-catalog` describes every `ScriptConfig` runtime setting: the seven canonical groups (`groups`) and one row per config path (`fields`) with its group, subgroup, label, description, type, unit, options, default, numeric bounds, secret and sealed markers, and the protocols and editor scopes it applies to. Two optional query parameters narrow the fields:

| Parameter | Effect |
| --- | --- |
| `protocol` | Only rows for that script protocol plus the universal rows (`jms-solace`, `jms-ibmmq` and `jms-servicebus` match exactly; `http/2` and `http/3` read as `http`). |
| `scope` | Only rows editable on that surface: `import`, `author`, `debug` or `scenario`. Any other value is a 400. |

```bash
curl -s "http://localhost:8080/api/v1/dsl/config-catalog?protocol=kafka&scope=scenario" \
  -H "Authorization: Bearer $APEXLOAD_API_KEY"
```

The dashboard ships the same catalog as a generated module (`dashboard/src/types/generated/runtimeConfigCatalog.ts`, written by `go run ./cmd/dslschema`), so every runtime settings surface names a setting with its catalog label and unit. `GET /api/v1/dsl/config-defaults` returns the engine's default `ScriptConfig`.

### 3. Sync Scripts With GitHub Enterprise And CI

GitHub Enterprise integration is project-policy enforced. Automation resolves credentials in this order, unless the system automation mode narrows it: project-policy GitHub App installation, per-user OAuth, then configured PAT fallback. API responses may include `auth_mode`, `remote_blob_sha`, `remote_commit_sha`, `policy`, `rate_limit`, and `check_run` fields.

Project policy controls allowed repositories, branches, path templates, direct-commit versus PR behavior, import/push permissions, bulk sync defaults, webhook auto-sync, and check-run publishing. Mutating routes reject requests outside that policy even when the connected GitHub identity can access more.

Useful GitHub endpoints:

- `GET /api/v1/integrations/github/connection` — Connection and auth mode for the caller
- `GET /api/v1/integrations/github/repos` — Repositories visible to the connection
- `GET /api/v1/integrations/github/branches` — Branches of a repository
- `GET /api/v1/projects/{id}/github/policy` — Read project GitHub policy
- `PUT /api/v1/projects/{id}/github/policy` — Update project GitHub policy
- `POST /api/v1/integrations/github/sync-jobs` — Create a bulk import/push job
- `GET /api/v1/integrations/github/sync-jobs/{id}` — Read a sync job
- `POST /api/v1/scripts/{id}/github/push` — Push a script
- `GET /api/v1/scripts/{id}/github/status` — Script sync status
- `POST /api/v1/tests/{id}/github/check-run` — Publish a check run for a result

Example project policy update:

```bash
curl -X PUT http://localhost:8080/api/v1/projects/project-1/github/policy \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "enabled": true,
    "allowed_repos": ["my-org/perf-scripts"],
    "allowed_branches": ["main", "release/*"],
    "path_template": "apexload/scripts/{project}/{ref_key}.json",
    "require_pull_request": true,
    "allow_import": true,
    "allow_push": true,
    "bulk_sync_enabled": true,
    "auto_sync_enabled": true,
    "checks_enabled": true,
    "app_installation_id": 12345678
  }'
```

Create a bulk import job:

```bash
curl -X POST http://localhost:8080/api/v1/integrations/github/sync-jobs \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "kind": "bulk_import",
    "project_id": "project-1",
    "owner": "my-org",
    "repo": "perf-scripts",
    "branch": "main",
    "path": "apexload/scripts"
  }'
```

Publish a check run for an APEX Load result:

```bash
curl -X POST http://localhost:8080/api/v1/tests/test-123/github/check-run \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "owner": "my-org",
    "repo": "perf-scripts",
    "script_id": "script-456",
    "commit_sha": "0123456789abcdef0123456789abcdef01234567",
    "conclusion": "success",
    "details_url": "https://apexload.example.com/#/test/test-123",
    "summary": "APEX Load SLA gates passed."
  }'
```

### 4. Assemble And Validate A Scenario

Scenarios combine scripts, load model, runtime settings, data pools, release context, and scheduling metadata.

To copy a scenario, read it, then create the copy with its groups and rows as read and
`"source_scenario_id": "<source id>"`. Runtime settings read back with credentials masked as
`[REDACTED]`; the create restores each one from the source's row of the same group (same script and
name), so the copy keeps the source's stored credentials. Without `source_scenario_id` (or where the
source has no credential at that place) a `[REDACTED]` value is refused. The source and the copy's
scripts must be in the same project. A copy whose restored credential is retired while it is saved (the
source's credential replaced, or the source deleted, on another controller) is refused with 409 and not
stored; copy it again. See [credentials in rows](RUNTIME_SETTINGS_PARITY.md#credentials-in-rows).

```bash
curl -X POST http://localhost:8080/api/v1/scenarios \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d @scenario.json

curl -X POST http://localhost:8080/api/v1/scenarios/validate-load-model \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d @scenario.json
```

Useful scenario endpoints:

- `GET /api/v1/scenarios` — List scenarios
- `POST /api/v1/scenarios` — Create a scenario
- `POST /api/v1/scenarios/validate-load-model` — Validate a load model
- `POST /api/v1/scenarios/size-from-goal` — Size a scenario from a goal
- `GET /api/v1/scenarios/load-models/templates` — Load-model templates
- `PUT /api/v1/scenarios/{id}/data-pools` — Retired: answers `410` with code `scenario_data_bindings_retired` (`GET` answers an empty list)
- `POST /api/v1/scenarios/{id}/schedules` — Create a schedule
- `GET /api/v1/scenarios/{id}/runtime-settings/report` — Effective runtime-settings report
- `GET`/`POST /api/v1/projects/{id}/scenario-drafts` — List or save scenario-builder drafts:
  incomplete work saved to the project, which no run, plan or schedule can launch
- `PUT /api/v1/projects/{id}/scenario-drafts/{draftID}` — Save a draft again, with the `revision`
  it was read at (`409` when someone saved it since)
- `DELETE /api/v1/projects/{id}/scenario-drafts/{draftID}` — Delete a draft; `?revision=` deletes
  it only at that revision, keeping later work

A scenario's or run's `runtime_settings` row (the root and each group's) has two shapes. Without
`override_fields` it is a v1 row: every section it gives replaces that whole section, except
`web_runtime`, `java_vuser`, the compact `browser` block and `env`, which merge the values given.
With a non-empty `override_fields` only the listed paths apply, and a value the row holds at a path the
list does not name is ignored and not stored. The write still succeeds; scenario create and save
responses and run create responses name those paths in `ignored_runtime_fields` (for example
`runtime_settings.base_url` or `groups[0].runtime_settings.think_time.type`), so add a path to
`override_fields` when its value should apply. An unknown `override_fields` path is refused with
400 `... invalid override_fields: unknown runtime override field "..."`, and a key inside the row that no
runtime setting reads, at any depth, is refused with 400 naming its JSON path (for example
`unknown runtime settings key groups[0].runtime_settings.kafka.sasl`) instead of being dropped. The same
check applies to `POST /api/v1/tests` (and its estimate and preflight), `POST /api/v1/remotes/{id}/runs`
(refused before anything reaches the remote controller), the Command Center group edit
(`PATCH /api/v1/tests/{id}/groups/{group}/runtime-settings`) and execution plan entry
`runtime_overrides`; keys outside the row stay tolerated. The same writes refuse a row whose
`override_fields` lists `env.KEY` with no `env` entry for `KEY`, with 400 naming where the row is
(for example `groups[0].runtime_settings: override_fields lists "env.REGION" but env has no "REGION"
entry; send the value (an empty string clears it)`). Library import (`POST /api/v1/library/import`,
the archive import and remote pull) refuses a scenario item carrying such a row as a 409 conflict
naming the row, and rolls back the whole import: nothing in the bundle is stored. A `runtime_settings` row given on
`POST /api/v1/tests` replaces the scenario's row at that place for the run. The
[runtime override rows reference](RUNTIME_SETTINGS_PARITY.md#runtime-override-rows) covers the path
grammar, the implicit paths, layer order and credential rules.

#### Metric SLAs

Metric SLAs are pass/fail limits on route latency and monitored metrics, judged once
when a run ends (the user guide's [Metric SLAs](APPLICATION_USER_GUIDE.md#building-a-scenario)
section has the model). The API carries them in three places:

- **System defaults** — `metric_slas.defaults` in `GET`/`PUT /api/v1/system/settings`.
  A `PUT` that omits `metric_slas` keeps the stored defaults; `"metric_slas": {}`
  clears them. A default has no `source_id`, an entry sent with an empty `id` is given
  one, and a write that changes the `family`, `metric` or `unit` of a stored id is
  refused. Up to 64 defaults.
- **Scenario and run layer** — `goal_config.metric_slas` on scenario and test create
  and update: `overrides` (keyed by a default's id; each may set `disabled`,
  `threshold`, `comparator`, `severity`) and `additional` (the scenario's own SLAs, up
  to 64 each). An override id that matches no default is kept and ignored. A scenario
  save is refused when it introduces an additional `id` that a system default already
  uses; an id stored before the default existed is set aside instead, as it is on a
  test or CI run. An additional SLA with a `source_id` needs that source bound to the run, and an enabled
  additional `monitor` SLA needs run monitoring on for the project; the run is refused
  otherwise. `goal_config.monitor_rules` is unchanged and its rules are reported as
  provider-pinned metric SLAs.
- **CI runs** — `goals.metric_slas` on `POST /api/v1/ci/runs`, the same object; see
  [CI/CD Integration](CICD_INTEGRATION.md#metric-slas).

An SLA is `{id, name?, family, metric, unit, source_id?, pack?, dimensions?, statistic,
comparator, threshold, severity, min_coverage_pct?, start_offset_seconds?,
end_offset_seconds?, enabled}`. `family` is `network_latency` (metrics `latency_ms`,
`probe_total_ms`, `dns_ms`, `connect_ms`, `tls_ms`, `ttfb_ms`, `jitter_ms` in `ms`, and
`probe_success_pct` in `percent`; for an HTTP or HTTPS target `latency_ms` is the TCP
connect time and `probe_total_ms` the whole probe), `monitor` (any metric a monitor reports; `unit`
may be empty when the collector reports none) or `device` (a device observer's series, one per
`device_label`: `app_crashes` and `app_not_responding` in `count`, `mem_pss_mb` and
`mem_pss_growth_mb` in `MiB`, `cpu_pct`, `battery_drop_pct` and `janky_frames_pct` in `percent`;
`avg` or `max` only, default minimum coverage 60). `statistic` is `avg`, `min` or `max`;
`comparator` is `lt`, `lte`, `gt`, `gte`, `eq` or `neq`; `severity` is `fail` or
`warning`. `dimensions` filters series: a series matches when it carries every pair.
`id` is required on an additional SLA (1 to 64 characters of `a-z`, `0-9`, `_` or `-`)
and `enabled` must be sent as `true`: omitted, the SLA is stored but not applied. A
`network_latency` SLA cannot carry `source_id` or `pack`. `min_coverage_pct` is 0 to
100 (omitted or 0 means 95, or 60 for the `device` family). `start_offset_seconds` and `end_offset_seconds` both count
from the start of load and bound the judged window; the end offset must be greater
than the start offset, and without it the window runs to the end of the run.

Two read routes serve editors that cannot read system settings (project Viewer and
up, service-account scope `read`):

- `GET /api/v1/projects/{id}/metric-slas` — `defaults`, `settings_revision`, `catalog`
  (`route_latency` metrics, `device` metrics and collector `packs`, each `dynamic` or
  with its fixed `metrics`), `monitoring_enabled`, the project's `sources` with the metrics each
  declares, and `limits`.
- `GET /api/v1/scenarios/{id}/metric-slas` — the scenario's resolved set: each entry
  has the `sla` with its `provenance` (`system_default`, `scenario_override` or
  `scenario`), an `applicability` (`applies`, `not_applicable`, `not_evaluated`,
  `blocks_start` or `unknown`), `matching_source_ids` and a `message`; plus
  `orphaned_overrides` and `shadowed_additional` (added SLAs set aside because a
  default uses their id).

A run's set is frozen when it starts and stored in its archive manifest; later edits
to settings or the scenario do not change a started or finished run.

#### IP Spoofing (Source-IP Pool)

Set a pool of local source IP addresses and APEX Load binds each virtual user to one of them
(round-robin, stable per VUser), so the run presents many distinct client source addresses to the
target — the LoadRunner "Multiple IP Addresses" capability, useful to defeat server-side IP
throttling or sticky load balancing. Configure it either in the script (`config.web_runtime.source_ips`)
or as a test-level runtime override:

```json
{
  "runtime_settings": {
    "web_runtime": { "source_ips": ["10.0.0.1", "10.0.0.2", "10.0.0.3"] }
  }
}
```

In the dashboard this is the **Source IPs (IP spoofing)** field (one IP per line) in the Script Editor's Runtime settings › Protocol behavior & session, and the **Source IPs** field in the same group of the scenario runtime-settings group editor.

- **HTTP-family protocols (`http`, `soap`, and `java_http`).** Binding applies across HTTP/1.1, HTTP/2, HTTP/3 (per-VUser QUIC UDP sockets bind the assigned source IP), `soap`, and `java_http`; non-HTTP protocols ignore the pool.
- **Generators must own the addresses.** Each generator host must already have these IPs configured on its network interfaces, or the connection fails at dial time (`bind: cannot assign requested address`). In distributed runs every generator uses the full pool — IPs are not partitioned per host.
- **Validated on create.** Each entry must parse as an IPv4/IPv6 address; an invalid value is rejected when the scenario or run is validated, rather than failing silently at runtime. A `web_runtime` override merges setting by setting even without `override_fields`, so supplying `source_ips` does not clear other `web_runtime` settings (e.g. `network_simulation`); most other sections of a v1 override replace the script's whole section.
- The LoadRunner `lr_enable_ip_spoofing` / `lr_disable_ip_spoofing` calls are accepted for import compatibility but are no-ops — binding is governed entirely by the `source_ips` pool.

### 5. Run And Control Tests

Create a run directly:

```bash
curl -X POST http://localhost:8080/api/v1/tests \
  -H "Authorization: Bearer $APEXLOAD_API_KEY" \
  -H "Content-Type: application/json" \
  -d @test-run.json
```

Add `reserve_launch_window: true` to create a manual-start reservation. The API stores the rounded reservation start in `scheduled_start_at`, sets status to `RESERVED`, and waits for `POST /api/v1/tests/{id}/start` before execution begins.

Control endpoints:

- `GET /api/v1/tests/{id}` — Run detail
- `POST /api/v1/tests/preflight` — Preflight a run before creating it
- `POST /api/v1/tests/{id}/start` — Start a queued or reserved run
- `POST /api/v1/tests/{id}/pause` — Pause
- `POST /api/v1/tests/{id}/resume` — Resume
- `POST /api/v1/tests/{id}/stop` — Graceful stop
- `POST /api/v1/tests/{id}/abort` — Hard abort
- `PATCH /api/v1/tests/{id}/vusers` — Scale VUsers
- `PATCH /api/v1/tests/{id}/goal-targets` — Adjust per-group TPS targets for a `goal_oriented` run. Request: `{"group":"<name>","target_tps":<float>}`. Response includes updated `goal_targets` map and the new aggregate `target_average_tps`. Broadcasts `goal_target_changed` on the WebSocket. Returns `409` if the test is not `goal_oriented`.
- `PUT /api/v1/tests/{id}/groups/{group}/parameters` — Replace editable parameters on a pre-start run group (`{"parameters": [...], "expected_revision": "..."}`); returns `409` on revision conflict or after start.
- `PATCH /api/v1/tests/{id}/duration` — Extend or shorten duration.
- `PATCH /api/v1/tests/{id}/move` — Move a run into another folder.
- `DELETE /api/v1/tests/{id}` — Delete a run record.
- `GET /api/v1/tests/{id}/metrics` — Current metrics snapshot.
- `GET /api/v1/tests/{id}/errors/evidence` — Live error evidence for a running test. Query params: `signature` (required — error pattern key), `action` (optional filter), `limit` (1–100, default 20). Response: `{test_id, signature, evidence:[]}` where each item carries `id`, `signature`, `action`, `group`, `timestamp`, `duration_ms`, `status`, `status_code`, `error_message`, and optional `snapshot`.
- `GET /api/v1/tests/{id}/sla-status` — SLA gate status for a run (includes `transaction_response_time_sla_results` with per-transaction thresholds, `required_met_pct`, provenance sources, and `not_observed` status for explicitly configured zero-sample transactions). For [metric SLAs](#metric-slas) it adds `metric_slas` (the run's set: frozen once the run has started, `metric_slas_frozen: true`; before that a preview from current settings) and `metric_sla_results` (each with `status` `pass`, `fail`, `warning`, `not_evaluated` or `not_applicable`, the worst `observed` value, series counts and up to 20 `series`). While a run is active the results are provisional and come with `metric_sla_provisional` (`evaluated_through`, the earliest point up to which every contributing source has been read, which never moves backwards while one controller keeps evaluating the run (a restart or another replica may answer with an earlier value); `evidence_from`, the oldest retained interval row, with `partial_window: true` when the store has trimmed the run's oldest rows so route latency results no longer reach the start of the run; `complete: false` when a refresh was cut short, a source is still being read, or some evidence (including the run's monitor list) could not be read, in which case the affected SLAs are `not_evaluated`; and `computed_at`). A provider source with more points than the provisional budget (or holding far more points than the budget in any metric, or out of time on three consecutive refreshes) is set aside: its SLAs stay `not_evaluated` until the run ends while `complete` stays `true`. Route latency SLAs held while probe spacing is still being learned are also `not_evaluated` with `complete` still `true`. Provisional results never set `sla_breached`, and `apexctl status` labels them provisional. Once the run ends the results are the final ones from the archive. While a finished run's archive is being finalized the endpoint answers `503` with `code: "sla_status_pending"` and `Retry-After`; a finished run whose acceptance evidence is incomplete reports `sla_incomplete: true`.
- `GET /api/v1/tests/{id}/provisional-analysis` — [Provisional readings](ROOT_CAUSE_ANALYSIS.md#provisional-readings-of-a-run-in-progress) of a run in progress: what changed in each steady load level that ended, and what might explain it. Response: `{schema_version, available, reason, readings}`, newest first, at most 5. Each reading carries `sequence`, `state` (`reading`, `nothing_found` or `skipped` with `skipped_reason`), `level` (with `read_from` when only its last part was read), `validity`, `changes` (with `order_unclear` when which was first cannot be told), `possible_explanations` (always `low` confidence) and `missing_evidence`. `reason` is `disabled` (the project does not compute and show root-cause analyses), `none_yet`, `not_held_here` (another controller drives, or drove, the run), `replaced` (the run's own analysis is complete) or `ended`; with `ended`, readings may still be listed. It answers 503 while the project's settings cannot be read. Nothing decides on these: they are not in SLA status, CI results, reports or exports.
- `POST /api/v1/tests/{id}/comparison-baseline/pin` — Pin a run as its release comparison baseline.
- `DELETE /api/v1/tests/{id}/comparison-baseline/pin` — Remove the pinned comparison baseline.
- `POST /api/v1/tests/{id}/baseline-comparisons` — Compare a finished run with one to five pinned runs. Request: `{"baseline_ids":["<run id>"], "regression_metrics":["successful_p95","device_ui_p90"], "allow_other_scenarios": false}`; `baseline_ids` is required (pinning a run does not select it), and `allow_other_scenarios: true` is needed when a baseline ran another scenario. The saved snapshot carries `transactions`, `resources`, `devices` (device observer step and whole-run rows, paired by device label and step; `device` names the device and `group` its observer group) and `verdict`; `device_ui_p90` and `device_launch_p90` judge the device step rows, each against every baseline: one that no row could be compared with gets its own `not_evaluated` entry with its `baseline_id` in `verdict.evidence`. `GET /api/v1/tests/{id}/baseline-comparisons/{comparison_id}` reads it again, with `?format=csv` for a CSV export.

`stop` lets each VUser finish its currently executing action, skips remaining think time/actions, and then runs teardown. `abort` hard-cancels active local work and sends `graceful: false` to distributed generators. Active requests remain durably `STOPPING` until teardown/archive finalization publishes a terminal `ABORTED` state; the control response therefore reports the current durable status plus `stop_requested` or `abort_requested`. Queued and other pre-start runs transition directly to `ABORTED`.

For `goal_oriented` runs, `GET /api/v1/tests/{id}` and `GET /api/v1/tests/{id}/metrics` include a `goal_targets` map keyed by group name. Each entry carries `target_tps` and `updated_at` so clients can display the current per-group throughput target alongside actual metrics.

When a gradual VUser change is in progress, `GET /api/v1/tests/{id}` includes `vuser_ramps` keyed by group name. Each ramp reports `start_vusers`, `target_vusers`, `started_at`, `ramp_duration`, and `ramp_duration_seconds` so clients can project the active ramp until it finishes.

If a run has `script_shakeout: true`, `POST /api/v1/tests/{id}/start` first executes a one-pass canary/shakeout for each script group. A clean shakeout starts the full run automatically. A failing shakeout returns HTTP `409` with `code: "script_shakeout_failed"`, `status: "shakeout_review"`, a `script_shakeout` evidence report, and `override_available` / `cancel_available` flags. To continue anyway, repeat the start call with `{"override_script_shakeout_failure": true}`; to cancel, call `POST /api/v1/tests/{id}/abort`.

### 6. Stream Live Events

Use the global WebSocket for dashboard-style updates:

```text
ws://<controller-host>:8080/api/v1/ws
```

Messages are JSON and include a `type` field such as `metrics_update`, `test_created`, `test_started`, `test_complete`, `test_failed`, `test_aborted` (with `aborted_by`: `user`, `controller_shutdown`, `controller_failover` or `controller`), `test_paused`, `test_resumed`, `script_shakeout_started`, `script_shakeout_passed`, `script_shakeout_failed`, `vusers_ramp_started`, `vusers_changed`, `duration_changed`, `latency_update`, `goal_target_changed`, and `rca_provisional` (one [provisional reading](ROOT_CAUSE_ANALYSIS.md#provisional-readings-of-a-run-in-progress) in `data`; it says nothing of the run's status).

`goal_target_changed` fires whenever `PATCH /api/v1/tests/{id}/goal-targets` succeeds and carries `test_id`, `group`, `target_tps`, `target_average_tps`, and `goal_targets` (a map of group name → `{target_tps, updated_at}`).

### 7. Download Reports And Archives

- `GET /api/v1/tests/{id}/report` — HTML report for a run
- `GET /api/v1/tests/{id}/archive/report` — Archive report (`format`, `profile` query parameters)
- `GET /api/v1/tests/{id}/archive` — Download the run archive
- `GET /api/v1/tests/{id}/archive/manifest` — Archive manifest
- `GET /api/v1/tests/{id}/archive/verify` — Verify archive artifact integrity; also states the digest of the evidence a root-cause analysis reads (`evidence_digest`)
- `GET /api/v1/tests/{id}/archive/comparison` — Baseline comparison
- `/api/v1/tests/{id}/archive/root-cause/…` — Root-cause analyses: request one, follow it, and read its result, charts, ticket, bundle, history and verdicts. The routes are listed under [Root-cause analysis service](ROOT_CAUSE_ANALYSIS.md#root-cause-analysis-service)
- `GET /api/v1/tests/{id}/archive/files/{name}` — Download one archive artifact

The archive report's `overview`, `by_action` and `by_group` count every retained
event together, requests and the transactions that wrap them: this is the mixed
legacy population. A script with per-action auto transactions therefore counts each
request twice, once as the request and once as its transaction. For counts that
match what the target received, read `metric_populations` (`action` for requests,
`transaction` for business transactions, `unknown` for older events that recorded
neither) or the `by_request` and `by_transaction` maps; the dashboard's report pages
read these.

The archive report JSON also carries `metric_sla_results` (metric SLA results, with a
run's older monitoring criteria projected as provider-pinned rows marked
`legacy: true`) and `metric_sla_rollup` (`total`, `passed`, `failed`, `warned`,
`not_evaluated`, `not_applicable`). The report CSV has the same rows in its SLA
section, and the `analysis_zip` bundle adds `metric_sla.csv`: one row per SLA and one
per judged series. `monitor_rule_results` stays as it was for existing consumers.

Percentiles say how they were computed in `percentile_quality`. The archive report's
`overview`, `metric_populations` and `by_*` rows, its SLA compliance rows and the
manifest's `transaction_rule_results` carry `approximate` once their percentiles
come from the duration sketch: past 20,000 observations for SLA rules and for the
overview and the request and transaction populations and tables (while a report's
40 MiB budget lasts), and past 1,024 for the other tables. Each is then within 0.5%
of the value at its rank. A value without the field used every observation, and the
report CSV writes `exact`. Load levels from archives older than the sketch say
`approximate_tdigest`. Live metrics carry `approximate_tdigest` or `averaged` when a
distributed window could not merge sketches because a generator predates them.

Some reporting endpoints accept `format` or `profile` query parameters where implemented, for example `format=html|json|csv|analysis_zip|pdf|docx|jsonl|parquet` and `profile=executive|engineer|audit`. `analysis_zip` on the archive report endpoint downloads row-based CSV tables plus a data guide while the original four-column report CSV remains available.

Usage accounting from `GET /api/v1/system/usage` may include a `by_user` array when run attribution exists. Each bucket follows the same usage bucket shape used by project and protocol summaries; historical runs without attribution are grouped as `unattributed`.

### 8. Federate Library Sources

Library APIs move reusable scripts, scenarios, results, and archives between this controller and a hosted team library. The dashboard surfaces these controls in the **Library Sources** boxes on Scripts and Scenarios. Remote definitions are system-admin managed; asset pull/push/import operations are scoped by project and the kind being moved.

Useful library endpoints:

- `GET /api/v1/library/catalog` — Local library catalog
- `POST /api/v1/library/export` — Export a script, scenario, or result bundle
- `POST /api/v1/library/import` — Import a bundle
- `GET /api/v1/library/remotes` — List remote library sources
- `POST /api/v1/library/remotes` — Create a remote (system admin)
- `GET /api/v1/library/remotes/{id}/catalog` — Remote catalog
- `POST /api/v1/library/remotes/{id}/pull` — Pull assets from a remote
- `POST /api/v1/library/remotes/{id}/push` — Push assets to a remote

### 9. Record, Replay, And Debug

Unified replay sessions use `/api/v1/replay/sessions/...` for draft and stored script replay. The older `/api/v1/script-debug/sessions/...` routes are deprecated compatibility aliases. Browser replay canary sessions still use `/api/v1/browser-replay/sessions/...`. The recorder routes manage proxy-captured HTTP traffic and conversion previews.

Useful recorder and replay endpoints:

- `GET /api/v1/recorder/status` — Recorder state. `proxy` says whether the calling browser can record through the proxy (`available`, `running`, `reason_code`: `not_started`, `production_disabled`, `configuration`, `bind_failed`, `stopped` or `loopback_only`, an operator-facing `reason`, and `private_targets_allowed`); `local_client` says whether the browser runs on the controller's host, and only then is `ca_cert_path` included
- `POST /api/v1/recorder/start` — Start a proxy recording. Answers `409` with `code: "proxy_unavailable"` and the `reason_code` when the caller cannot use the proxy: it is not listening, or it listens only on the controller's loopback address and the caller is not on that host (`loopback_only`). A session counts the requests the proxy refused for a private target in `rejected_requests`, with the latest host in `last_rejected_host`
- `POST /api/v1/recorder/{id}/transactions/start` — Mark the start of a named transaction on a recording or paused session (`{"name": "Login"}`); `/transactions/end` ends one (`{"name"}`, or the innermost open transaction without one), and `/notes` adds a note (`{"text"}`) for the next recorded request. Each answers with the session summary (`markers`, `open_transactions`) and the `marker` added; `409` once the session has stopped
- `POST /api/v1/recorder/{id}/stop` — Stop a recording. Transactions still open end at the stop, with a warning on the session
- `POST /api/v1/recorder/{id}/convert/preview` — Preview conversion to a script
- `POST /api/v1/recorder/{id}/convert` — Convert a recording
- `POST /api/v1/scripts/replay/sessions` — Start a replay session for a draft script
- `POST /api/v1/scripts/{id}/replay/sessions` — Start a replay session for a stored script
- `GET /api/v1/replay/sessions/{session_id}` — Read a session (canonical)
- `POST /api/v1/replay/sessions/{session_id}/step` — Step a paused session
- `GET /api/v1/replay/sessions/{session_id}/export` — Export a session
- `POST /api/v1/scripts/browser-replay/sessions` — Start a browser replay canary for a draft

### 10. Govern Assisted Authoring

The assisted-authoring surface is policy-gated and defaults to the deterministic local provider. External LLM integration is not wired by default. AI draft output cannot directly become a reusable script: drafts enter an authoring session and must pass structural validation, diff review, replay evidence, and explicit approval.

- `GET /api/v1/ai/policy` — AI policy
- `GET /api/v1/ai/authoring/contract` — Authoring contract
- `POST /api/v1/ai/drafts` — Generate a draft into an authoring session
- `POST /api/v1/scripts/authoring/sessions` — Create an authoring session
- `POST /api/v1/scripts/authoring/sessions/{id}/approve` — Approve a session into the script library
- `GET /api/v1/ai/review-queue` — Review queue

### 11. Manage Data Pools And Secrets

Data pools are project-scoped reusable row sets. A script links the data it reads (a data pool or a live table); a scenario holds no data bindings, and a scenario create, update or load-model validation that sends a non-empty `data_pools` is refused with `400` and code `scenario_data_bindings_retired`. An execution-plan entry or a run can still bind a data name for its own runs. Per-group parameter overrides (`parameter_overrides`) can be set on scenarios (`groups[].parameter_overrides: {param: patch}`), execution-plan entries (`entries[].parameter_overrides: {group: {param: patch}}`), and run creation requests (`groups[].parameter_overrides: {param: patch}`), and effective inputs can be previewed with `POST /api/v1/scenarios/effective-inputs` or inspected on a run via `GET /api/v1/tests/{id}/inputs`. On `POST /api/v1/scenarios/effective-inputs`, top-level `data_pools` is refused when non-empty (`400`, `scenario_data_bindings_retired`); `plan_entry.data_pools` and `run.data_pools` replace the data a script supplies under the same data name. On `POST /api/v1/tests`, `data_pools` is the run's own binding list; each binding replaces the data a script supplies under its data name. The default `access_mode: read_only` snapshots rows into the run without mutating the durable data pool. Explicit `access_mode: live` enables [run-scoped tables](LIVE_DATA_TABLES_RUNTIME.md), or a [project table reference](PROJECT_LIVE_TABLES.md) with shared lifetime across admitted runs. The legacy `read_write` and `consume` access modes remain rejected; use the explicit live-table contract for runtime coordination. Application and project secrets back the `{{secret.name}}` template namespace and expose metadata/status without returning secret values. For an application, use `/api/v1/applications/{id}/secrets` to list or create, `/secrets/status` to resolve effective status, `/secrets/{name}/usage` to inspect assigned script consumers, and `PUT /secrets/{name}` to rotate. Application values override project values for managed runs targeting that application; see the generated [API reference](#/swagger) for request and response contracts.

Row `status` is free text; rows whose status is `consumed`, `used`, `disabled`, `inactive`, or `exhausted` are excluded from run snapshots, exports with `?status=active`, and load-model row counts — every other status (including blank) executes. Archiving a data pool (`archived_at`) blocks new bindings, imports, and run creation until it is restored; on `PUT /api/v1/data-pools/{id}` an omitted `archived_at` leaves the archive state unchanged, an explicit `null` restores, and a timestamp archives. `PUT` requests must echo the previously read `updated_at` (data pools) or `version` (rows) as an optimistic-concurrency token; a mismatch returns `409`.

`GET /api/v1/data-pools/{id}` and `GET /api/v1/data-pools/{id}/rows` page rows with `limit` (at most 100) and `offset`, or with `cursor` for a stable keyset sweep. They also search and sort on the server:

- `search` keeps rows that have a value containing the text, ignoring letter case. Keys and row status are not searched. It is trimmed and holds at most 200 characters.
- `sort` names a column; `order` is `asc` (the default) or `desc`. Numbers sort by value, then text by its lower-case form, and blank or missing values come last in both directions. Rows with equal values keep their stored order. A column the data pool lists, or that any row carries, can be sorted; another answers `400`.
- `total` is how many rows match, `unfiltered_total` the data pool's row count, and `has_more` is `offset + count < total`.
- A sorted read pages up to row 10,000: a page that reaches past it is cut short there (the answer's `limit` says so), and an `offset` of 10,000 or more answers `400`, so narrow the search.
- Send the `revision` of the first page back as `revision` on later pages. If the rows changed in between, the answer is `409`: reload from offset 0. This works for plain offset pages too. A page read while the rows kept changing comes back with an empty `revision`, which fences nothing: read it again before using it as a precondition (for example `if_rows_revision` on delete).
- `search`, `sort`, `order` and `revision` cannot be combined with `cursor` (`400`).
- A search or sort reads the whole data pool, so the controller runs two at a time; a request that waits more than 10 seconds for its turn gets `503` with `Retry-After: 1`.

- `GET /api/v1/data-pools` — List data pools
- `POST /api/v1/data-pools` — Create a data pool
- `GET /api/v1/data-pools/{id}` — Get a data pool with a page of its rows (search, sort and paging as above)
- `PUT /api/v1/data-pools/{id}` — Update or archive a data pool
- `GET /api/v1/data-pools/{id}/rows` — List a page of rows (search, sort and paging as above)
- `POST /api/v1/data-pools/{id}/rows/import` — Import rows (MCP `full` toolset: `data_pool_rows_import`, with optional `dry_run` preview)
- `GET /api/v1/data-pools/{id}/rows/export` — Export rows (MCP `full` toolset: `data_pool_rows_export`)
- `POST /api/v1/scenarios/effective-inputs` — Preview effective data bindings and parameters for a scenario, execution-plan entry, or run draft
- `GET /api/v1/tests/{id}/inputs` — Get effective data bindings and parameters for a run (or its frozen snapshot after start)
- `GET /api/v1/projects/{id}/secrets` — List secret metadata
- `POST /api/v1/projects/{id}/secrets` — Create secrets
- `POST /api/v1/projects/{id}/secrets/status` — Check secret status
- `PUT /api/v1/projects/{id}/secrets/{name}` — Rotate a secret
- `PUT /api/v1/projects/{id}/secrets/{name}/bound-values` — Replace a secret's bound values
- `GET /api/v1/projects/{id}/secrets/{name}/usage` — Where a secret is used

A secret can carry up to 16 **bound values**: named, non-secret values stored with it, such as the user name that belongs to a password. Send them as `bound_values: [{"name": "username", "value": "svc_load"}]` on a create item. Names start with a letter and hold up to 32 letters, digits or underscores; they are case-insensitive and returned lower-case. `value`, `secret` and `name` are reserved, and a name that looks like a credential (`password`, `token`, `api_key`, …) is refused, because bound values are not encrypted and are returned in clear by the list and status endpoints. Each value is 1–1024 bytes with no control characters and no leading or trailing whitespace. A bound value may not be the secret's own value (whitespace around the value aside): create and rotate return 400 for one, and a rotation that keeps the bound values checks its new value against them. The `bound-values` route below never compares with the stored value, because editors cannot read it.

List, create and rotate responses return a secret's `bound_values` and its `bound_values_revision`. To change only the bound values, send `PUT …/secrets/{name}/bound-values` with the full new list and the `expected_bound_values_revision` you read; a stale revision returns 409. This route is open to editors (rotating the value stays admin-only) and follows rotation's shared-usage rule: when more than one script consumes the secret, send the current `expected_usage_revision` and `acknowledge_shared_usage: true`. An admin can also send `bound_values` and `expected_bound_values_revision` with a rotation so the value and its bound values change in one write; without them, rotation keeps the bound values. `PUT /api/v1/applications/{id}/secrets/{name}/bound-values` works the same way for application secrets; only a secret stored in the application can be edited there, so override an inherited project secret first.

Secret writes are intentionally unavailable to service accounts even when the account has broad roles; use an authorized human workflow and audit the result. A partial batch failure can report already-created entries, the failed entry, and unattempted entries, so clients should read the response and refresh status before retrying.

### 12. Orchestrate Execution Plans, Reservations, And CI Runs

Execution plans group ordered scenario entries with per-entry runtime/data-pool overrides. An entry's `runtime_overrides` row is merged onto the scenario's runtime defaults for that entry's run: in it, a non-empty `override_fields` list means only the listed fields are overridden; without it, each section the override gives replaces that whole section and the sections it does not give keep the scenario's (stored rows from before `override_fields` keep this behavior). An empty object means no override. See the [runtime override rows reference](RUNTIME_SETTINGS_PARITY.md#runtime-override-rows). A create or update is refused with 400 when an entry's `runtime_overrides`:

- holds a typed password, token, URL credential or credential-shaped username: credentials must be exact `{{secret.NAME}}` references to project secrets;
- holds the `[REDACTED]` placeholder a masked read of an older entry returns: replace it with a reference or clear it;
- repeats a key in one object, including setting and header names that differ only in letter case (env names and other map keys are case-sensitive, so `API_TOKEN` and `api_token` are two variables);
- holds a credential in `java_vuser.additional_vm_parameters`, which neither a typed value nor a reference can carry;
- names an unknown `override_fields` path or `browser.har_artifact_dir`.

`run_mode` accepts `parallel` or `sequential`. Sequential execution is dependency-gated: each enabled entry starts only after the previous run reaches a terminal state. The entry failure policy determines whether a failure halts the sequence or skips onward. Parallel plans create their enabled entries eagerly. Persisted plan-run state supports recovery after controller restart or HA takeover. Recovery closes only a run that an earlier controller or leader term left unfinished; a run the current leader is still creating is never treated as interrupted.

- `POST /api/v1/execution-plans` — Create a plan
- `PUT /api/v1/execution-plans/{id}` — Update a plan
- `POST /api/v1/execution-plans/{id}/runs` — Materialize and run a plan
- `GET /api/v1/execution-plans/{id}/runs/{runId}` — Read a plan run
- `POST /api/v1/execution-plans/{id}/schedules` — Create a plan schedule

Capacity reservations protect a project/time window and can optionally target a fleet pool. New reservations always start `pending`; approval and run binding use dedicated endpoints.

- `POST /api/v1/capacity/timeslots` — Create a reservation (starts `pending`)
- `POST /api/v1/capacity/timeslots/availability` — Check availability
- `POST /api/v1/capacity/timeslots/{id}/approve` — Approve
- `POST /api/v1/capacity/timeslots/{id}/bind` — Bind to a run

Controller-backed GitHub Actions runs require project policy plus either the GitHub OIDC exchange or an approved `ci_runner` service account. Use an `Idempotency-Key` on create so retries recover the same accepted attempt.

- `POST /api/v1/ci/runs` — Create a CI run (`goals.metric_slas` adds metric SLA overrides and SLAs for the run; the response carries `metric_sla_results`)
- `GET /api/v1/ci/runs/{id}` — Read a CI run
- `POST /api/v1/ci/runs/{id}/abort` — Abort a CI run

### 13. Operate Fleet And Monitoring Integrations

Fleet APIs expose live capacity, load zones, alerts, persistent pool/metadata records, lifecycle controls, and provisioning requests. Cordon excludes new placement; drain marks a generator as draining; evacuation supports `{"dry_run":true}` before moving/handling affected distributed runs. Provisioning requests are recorded honestly as `not_configured` when no live cloud/Kubernetes provisioner is installed.

- `GET /api/v1/fleet/capacity` — Live capacity
- `GET /api/v1/fleet/generators` — Generator metadata
- `POST /api/v1/fleet/generators/{id}/cordon` — Exclude from new placement
- `POST /api/v1/fleet/generators/{id}/drain` — Mark draining
- `POST /api/v1/fleet/generators/{id}/evacuate` — Evacuate (supports `dry_run`)
- `POST /api/v1/fleet/provision-requests` — Record a provisioning request

Monitoring collectors use one-time registration/rotation tokens. The heartbeat route is authenticated in-handler with that collector token (Bearer or `X-APEXLoad-API-Key`), not ordinary human RBAC middleware. Imported Grafana dashboards follow inspect/preview/commit-style workflows and do not silently create unsupported live integrations.

- `POST /api/v1/monitoring/collectors` — Register a collector
- `POST /api/v1/monitoring/collectors/{id}/heartbeat` — Collector heartbeat
- `POST /api/v1/monitoring/collectors/{id}/rotate-token` — Rotate a collector token
- `POST /api/v1/monitoring/dashboards/import/grafana/preview` — Preview a Grafana import
- `POST /api/v1/monitoring/dashboards/import/grafana/commit` — Commit a Grafana import

### 14. Inspect Entitlements And Import External Results

Entitlements are a read-only self-hosted projection of enabled bundles, configured limits, and current usage. They do not implement a licensing engine or enforce limits.

- `GET /api/v1/system/entitlements` — Entitlements projection
- `GET /api/v1/system/entitlements/usage` — Usage against configured limits
- `GET /api/v1/projects/{id}/entitlements/usage` — Project-level usage
- `POST /api/v1/results/import` — Import external results
- `GET /api/v1/results/imports` — List external result imports

## Generated Endpoint Map

The exhaustive route inventory and inferred portable contract are generated from the controller route/handler code. Use the dashboard Swagger page, [swagger.yaml](swagger.yaml), or [api-endpoint-catalog.json](api-endpoint-catalog.json) when automation needs the complete current route surface. Use this guide and focused runbooks for semantic validation, conditional behavior, and operational examples.

## Operational Tips

- Prefer service accounts for CI/CD and external automations.
- Onboard local users before enabling production OIDC or trusted-header access for a team.
- Use `GET /api/v1/auth/effective-access` before enabling UI or pipeline actions for a principal.
- Use user activity filters when investigating changes across timeframe, domain, project, action, or status.
- Validate scripts and load models before creating or running tests.
- Scope list calls with `project_id`, `application_id`, and `release_id` to keep automation deterministic.
- For GitHub automation, prefer GitHub App installation tokens; reserve PAT fallback for explicitly headless environments.
- Configure project GitHub policy before enabling bulk sync, webhook auto-sync, or check-run publishing.
- Archive run evidence after release gates and export audit events for governance changes.
- Use `GET /api/v1/system/parity-status` and support matrix endpoints when building external readiness checks.

## Start with the REST API

Use the REST API for integrations, the CLI for pipelines, or MCP for agent-driven workflows. They operate on the same project-scoped resources. The [API Reference](#/swagger) is generated from controller routes; the [workflow guide](API_USER_GUIDE.md#core-workflows) describes conditional behavior and multi-step operations.

### Connect and verify access

Use the controller's reachable origin plus `/api/v1`. Hosted deployments usually use HTTPS through their configured ingress. The default `localhost:8080` address is a local example, not a universal production address. The dashboard development server normally proxies `/api` from localhost:4000.

Ask an authorized administrator for a service-account key with the project roles and token scopes needed for your task. Set `APEXLOAD_API_KEY` in your shell or CI secret store. A key is shown only once when created or rotated. Never paste it into a shared script or report. See [API authentication](API_USER_GUIDE.md#authentication).

```bash
export APEXLOAD_URL=http://localhost:8080/api/v1
curl --fail-with-body "$APEXLOAD_URL/system/health"
curl --fail-with-body -H "Authorization: Bearer $APEXLOAD_API_KEY" "$APEXLOAD_URL/auth/me"
curl --fail-with-body -H "Authorization: Bearer $APEXLOAD_API_KEY" "$APEXLOAD_URL/projects"
```

These are read-only checks. Expect HTTP 200, controller health information, the authenticated identity, and projects visible to that account. An empty project list can be a scope issue. A 401 means authentication failed; a 403 means an authenticated request was denied. Follow [authentication troubleshooting](HELP_CENTER.md#authentication-or-permission-denied).

### Create, validate and run

Save the complete JSON example from [Your first test](HELP_CENTER.md#create-and-prove-the-script) as script.json and replace its base URL with a target reachable from the execution environment. Use [API workflows](API_USER_GUIDE.md#core-workflows) to create the script in your project, validate it, assemble a scenario, and start a run. Those operations create state and the run sends traffic; use the required project and release identifiers rather than copying someone else's IDs.

For a local CLI exercise, the same script can be validated and executed without creating controller resources:

```bash
apexctl script validate --script script.json --format json
apexctl run --script script.json --vusers 1 --duration 30s
```

Expect validation to succeed before running. Inspect errors and the report rather than treating process completion as a performance verdict. Use [CLI & CI/CD](APPLICATION_USER_GUIDE.md#automating-apex-load) for exit codes and [CI pipeline examples](CICD_INTEGRATION.md#copy-ready-github-actions-gates) for controller-backed pipelines.

### Responses and recovery

| Status | Meaning | Next step |
| --- | --- | --- |
| 200 / 201 | Read or creation succeeded | Read the returned identity and resource IDs. |
| 202 | Work accepted asynchronously | Poll the documented status resource. |
| 400 | Invalid input | Read the validation message and correct the request. |
| 401 | Missing or invalid identity | Check the key, session and controller URL. |
| 403 | Permission or scope denied | Check both roles and token scopes. |
| 404 | Resource unavailable | Verify IDs and project scope. |
| 409 | Conflict or admission gate | Inspect the response; resolve revision, capacity or approval requirements before retrying. |
| 429 / 5xx | Throttling or service failure where declared | Preserve request context, inspect service health, and retry only when the operation is safe or idempotent. |

Error bodies normally include `error`; some workflows include structured evidence or partial results. Download endpoints may return CSV, HTML, ZIP or binary artifacts. The operation's [generated reference](#/swagger) describes declared response contracts. Do not blindly retry a mutation after an ambiguous network failure.

### Advanced local development

In local dev auth mode, `X-APEXLoad-Dev-View: admin|user` and `X-APEXLoad-Dev-Project-ID: <project-id>` simulate dashboard access. Production auth modes ignore these headers. Use service-account identity for automation; see [identity operations](AUTH_RBAC_OPERATIONS_RUNBOOK.md) for deployment configuration.
