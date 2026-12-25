# AI-Assisted Workflows

APEX Load's AI workflow is governed, deterministic by default, and authoring-session first. AI can generate drafts, suggest repairs, explain artifacts, and summarize archived run evidence, but it cannot silently save or promote a reusable script.

## Contract

`GET /api/v1/ai/authoring/contract` publishes the code-owned AI authoring contract:

- Allowed sources: OpenAPI, HAR, sample requests, user story text, and existing scripts.
- Required evidence: provenance, diff review, structural validation, replay-before-save evidence, and approval.
- Promotion rule: AI output is saved as an authoring session only; reusable script creation still goes through `POST /api/v1/scripts/authoring/sessions/{id}/approve`.
- Audit events: `ai.draft.generate`, `ai.repair.suggest`, `ai.explain`, `ai.root_cause.summarize`, and the existing authoring approval/audit export events.

## Policy

`GET /api/v1/ai/policy?project_id=...` returns enabled state, allowed providers, redaction posture, retention posture, audit export paths, and project-specific disablement.

Environment controls:

| Setting | Purpose | Default |
| --- | --- | --- |
| `APEXLOAD_AI_ENABLED` | Set to `false`, `0`, `off`, `no`, or `disabled` to disable AI assistance globally. | enabled |
| `APEXLOAD_AI_DISABLED_PROJECTS` | Comma-separated project IDs where AI assistance is disabled. | none |
| `APEXLOAD_AI_ALLOWED_PROVIDERS` | Comma-separated provider allow-list. | `deterministic-local,mocked-provider` |
| `APEXLOAD_AI_REDACTION_POSTURE` | Label surfaced in policy and workflow responses. | `standard-redaction` |
| `APEXLOAD_AI_ARTIFACT_RETENTION_DAYS` | Retention label for AI draft/review evidence. | `30` |

The built-in `deterministic-local` provider is the production-safe local contract implementation. `mocked-provider` exists for golden fixtures and provider contract tests.

## Draft Generation

`POST /api/v1/ai/drafts` accepts:

- `source_type`: `openapi`, `har`, `sample_request`, `user_story`, or `existing_script`
- `project_id`
- optional `provider`
- optional `name`, `source_name`, `text`, `prompt`, `source_payload`, or `existing_script_id`
- optional `create_session` flag, defaulting to `true`

The response includes a generated DSL draft, validation results, AI guardrail status, authoring health, repair hints, policy snapshot, citations, and a review queue item when a session was created.

Generated drafts carry:

- `generated_by`
- `generated_from = ai_generated`
- import metadata source `ai_generated`
- preserved `ai_contract_version`, `ai_source_type`, `ai_provider`, `diff_reviewed=false`, `replay_status=not_run`, and `validation_status`

Because diff review and replay evidence start missing, AI-generated sessions are blocked until the user completes the review path.

## Repair Suggestions

`POST /api/v1/ai/repairs` accepts an inline `script`, `script_id`, or `session_id` and returns deterministic suggestions for:

- validation blockers
- data-source fit blockers
- correlation gaps
- hard-coded bearer/session/token/password data
- missing assertions
- unstable browser waits/selectors
- TruClient Web 2.0 selector repair against imported object descriptors and replay DOM evidence
- runtime parity warnings

The endpoint also returns a preview script for safe, mechanical fixes such as adding a `status_code` assertion or browser readiness wait. Preview output remains a draft and is not promoted automatically.

## Explain Mode

`POST /api/v1/ai/explain` supports:

| `target_type` | Evidence source |
| --- | --- |
| `script` | Inline script or stored script ID, validation, runtime report path, AI guardrails |
| `scenario` | Inline scenario draft or stored scenario ID, script composition, runtime report path |
| `runtime_settings` | Unified runtime settings support matrix |
| `report` | Inline archived report or run archive ID, the run's resolved root cause, run summary, completeness |

Every explanation includes citations and limitations so prose is grounded in local artifacts.

## AI Root Cause

`GET /api/v1/tests/{id}/archive/ai-root-cause` wraps the deterministic run summary (`apexload.root_cause.v1`) in an AI workflow response. `status`, `summary` and `root_cause` are the run's health and name no cause; `resolved` is the run's [one root-cause answer](ROOT_CAUSE_ANALYSIS.md#one-answer-per-run). No provider writes the text, so `provider` is always the deterministic one, whichever the query asks for. The response cites the archive report, root-cause engine, and AI contract, and declares that conclusions are evidence-bound to local metrics, errors, resource samples, browser evidence, and imported telemetry.

## Review Queue

`GET /api/v1/ai/review-queue?project_id=...` lists generated or repaired authoring sessions that still need review. Each item includes provider/source provenance, guardrail status, approval readiness, blocking health inputs, and next actions.

The queue complements the broader authoring session APIs and gives dashboard/workflow clients a direct AI-specific review lane.

## MCP Server Integration

Coding and operations agents invoke APEX Load's deterministic authoring, run management, analytics, browser intelligence, and root-cause analysis workflows through the Python Model Context Protocol bridge in `mcp/` (see `mcp/README.md` for stdio client setup and tool contracts).

The bridge's default toolset, `agent`, is the curated result tools (`apex_run_brief`, `apex_get_finding`, `apex_wait_for_run` and others, over the `apexload.agent_brief.v1` contract in `docs/contracts/agent-v1`). The tools below are in the `full` toolset: set `APEXLOAD_MCP_TOOLSETS=full`, or `agent,full` for both.

- **Deterministic authoring and review sessions**: Agents inspect `ai_authoring_contract` and `ai_policy`, generate or repair drafts via `ai_drafts`, `ai_repairs`, `ai_explain`, and `ai_review_queue`, validate and replay drafts (`script_validate_draft`, `script_replay_draft`, `script_diagnose_replay`, `script_authoring_correlation_preview`), and manage conditional edits using `script_get` / `scenario_get` (`query.view="authoring"`) paired with `if_match` on `script_update` / `scenario_update`. AI drafts remain authoring sessions until explicitly promoted via `script_authoring_session_approve`.
- **Run orchestration and governed monitoring**: Agents estimate and manage runs (`run_estimate`, `run_create`, `run_start`, `run_pause`, `run_resume`, `run_stop`, `run_metrics`, `run_sla_status`) and inspect project-scoped Prometheus, Dynatrace, and Elasticsearch/OpenSearch telemetry (`prometheus_*`, `dynatrace_*`, `elastic_*`, `run_monitors_get`, `run_monitor_series`, `run_monitor_evidence`).
- **Browser intelligence and RCA v2 narration verification**: Agents query finalized browser findings, interaction patterns, journey accounting, synthetic/native HAR entries, and revisioned analysis policies (`run_archive_browser_findings`, `run_archive_browser_interactions`, `run_archive_journeys`, `run_archive_browser_har_entry`, `analysis_policy_*`). For root-cause analysis, agents trigger or read v2 assessments (`run_rca_analyze`, `run_rca_status`, `run_rca_assessment`), fetch the bounded `apexload.rca_bundle.v2` evidence bundle (`run_rca_bundle`), verify narrative citations and numeric rounding against that bundle (`run_rca_check_narration`), and persist immutable sidecar critiques (`run_rca_critique_add`, `run_rca_critiques`) without altering the underlying deterministic assessment. Where a project turns on `root_cause.narrate` and the AI policy allows the configured provider, editors and agents can also have that provider write an analysis up (`run_rca_write_up`); only a text whose every sentence passes the strict narration check is returned (see [Root-cause analysis](ROOT_CAUSE_ANALYSIS.md)).
- **Two-tier agent safety fence**: Controller RBAC and token scopes remain authoritative, while the `mcp/` bridge enforces `confirm: true` on mutating tools and both `confirm: true` and a non-empty `reason` on destructive or administrative tools before any HTTP request is sent.

## Runtime Settings AI Agent

System administrators can configure an optional advisory LLM companion under **Settings → AI agent** supporting `openai_compatible`, `anthropic`, and `gemini` wire protocols. The integration is disabled by default (`enabled: false`), remains subject to `APEXLOAD_AI_ENABLED` and `APEXLOAD_AI_DISABLED_PROJECTS` policy controls (`APEXLOAD_AI_ALLOWED_PROVIDERS` permits configured agent providers unless an explicit allowlist omits them), and uses direct HTTP/HTTPS transport without reading proxy environment variables (`https` required in production unless `APEXLOAD_AI_AGENT_ALLOW_INSECURE_HTTP=true`, custom CAs supported via `ca_cert_file`, cross-origin redirects blocked). Gemini requests pass the API key via `x-goog-api-key` header (never query strings) and filter out `thought: true` reasoning parts.

Across both **Author** and **Debug**, the right utility rail adds contextual **`Help`** and shared **`Agent`** tabs alongside each surface's existing primary tabs (such as `Context` / `Insights`, `Parameters`, and Debug `Variables` / `Run configuration`). One conversation per script persists across center tabs and between Author and Debug until cleared or switched to another script.

- **Sealed credentials**: A write-only API key stored via **Settings → AI agent** is envelope-encrypted with `pkg/keywrap` outside `system_settings`, AAD-bound to provider and normalized `base_url`, and takes precedence over `APEXLOAD_*` controller environment variables (`api_key_env_var`).
- **Surface-aware context minimization**: Companion chat requests tailor `page_context` to the active workspace and tab — Author **Runtime settings** sends catalog field metadata/help, active group/section, and scrubbed config warnings; Author structural/data tabs send selected step structure (action type, extractor variable names, assertion counts — no headers/bodies) or parameter/dataset schema names (never CSV rows or literal values); **Debug** sends active debug tab context, scrubbed replay step outcome and diagnosis category/cause, unresolved variable names, and active session override field paths alongside host-masked script `config` (`<host>` preserving scheme and ports, header/capability values redacted to `[present]`, credentials stripped via `pkg/scriptdisclosure`) — never raw response bodies, request payloads, cookies, CSV datasets, credentials, or environment values.
- **Validated setting proposals (`Apply to session` vs `Apply to draft`)**: Providers may emit `propose_setting_changes` tool calls, which `pkg/api/ai_agent_proposals.go` strictly validates against author-scope scalar `pkg/dsl` catalog entries (blocking unknown/retired/non-scalar paths, out-of-range numbers, invalid enums, redaction sentinels, no-ops, and plaintext literals on `Secret`/`ImportReference`/`Sealed == "always"` fields) before returning proposal cards (`Confirm apply` required for `caution` changes). In **Author**, validated cards offer **Apply to draft**; in **Debug**, scenario-overridable proposals offer **Apply to session** (updating ephemeral `runtime_overrides` without dirtying the script draft, except paths owned by Debug options, skipped `pacing` settings, active browser-emulation `User-Agent` overrides, or WS-Security sub-fields without a username) alongside a secondary **Apply to draft** option. Audit logs record only `proposal_paths` (never values).
- **Route contracts and RBAC**: Project-editor chat, global viewer status availability, and admin-only credential/connection-test endpoints are declared in the generated API reference (`docs/swagger.yaml` and `GET /api/v1/docs/endpoint-catalog`).

## Verification

Current backend evidence:

- `pkg/api/ai_assistance.go`
- `pkg/api/ai_assistance_test.go`
- `pkg/api/ai_agent_settings.go`, `pkg/api/ai_agent_credentials.go`, `pkg/api/ai_agent_provider.go`, `pkg/api/ai_agent_proposals.go`, `pkg/api/ai_agent_context.go`, `pkg/api/ai_agent_handlers.go`, `pkg/api/ai_agent_test.go`
- `pkg/api/authoring_ai_guardrails.go`
- `pkg/api/c4_analysis_integrations_test.go`

Run:

```bash
go test ./pkg/api -run 'TestAI|TestAIAuthoring|TestAIRoot'
go test -timeout=20m ./...
```
