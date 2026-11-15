# Runtime Settings Parity

This is the W3 evidence record for runtime settings parity across APEX Load's current Web/API, browser, and migration workflows.

## API Contract

| Endpoint | Purpose |
| --- | --- |
| `GET /api/v1/runtime-settings/support-matrix` | Unified runtime setting matrix across HTTP, browser, SOAP, Java-over-HTTP, WebSocket, gRPC, JMS, DevWeb, HAR, JMeter, and Enterprise Script Archive Web HTTP/HTML. |
| `GET /api/v1/scripts/{id}/runtime-settings/report?format=json\|csv` | Script-level runtime setting parity export for migration review and support handoff. |
| `GET /api/v1/scenarios/{id}/runtime-settings/report?format=json\|csv` | Scenario-level runtime setting parity export after scenario/runtime overrides are applied. |

`POST /api/v1/scenarios/validate-load-model`, `POST /api/v1/tests/estimate`, `POST /api/v1/scenarios`, and `POST /api/v1/tests` use the same runtime review contract. Compatibility-only settings are surfaced as review warnings; settings that would silently mislead execution, such as browser `download_resources=recorded` without recorded-resource metadata, block save/run.

Stored override paths: scenario, group, run and plan entry rows list the paths they override in `override_fields`, and every write path validates them. Renaming or removing a `ScriptConfig` JSON tag (or a map or section an override path names) therefore needs either an alias in `normalizeOneRuntimeOverrideField` (`pkg/api/runtime_overrides.go`) or a row migration in the same release: a stored row that still lists the old path otherwise makes its scenario refuse to run (`runtime_settings_issues`) until its runtime settings are saved again, and the runtime settings editor offers to remove the path.

## Status Vocabulary

| Status | Meaning |
| --- | --- |
| `executed` | APEX Load executes this setting in the named runtime path. |
| `partial` | APEX Load executes a defined subset and preserves or warns on the rest. |
| `compatibility_only` | APEX Load preserves the setting for migration/reporting, but does not execute its semantics. |
| `non_applicable` | The setting has no equivalent meaning for the protocol/runtime scope. |
| `blocked` | The setting prevents save/run until repaired or changed. |
| `planned` | The setting is future work and must not be claimed as executable. |

## Runtime Presets

The support endpoint publishes six reusable profiles:

| Preset | Purpose |
| --- | --- |
| `ci_smoke` | Fast deterministic validation for pull requests and import sanity checks. |
| `release_gate` | Balanced release qualification with snapshots and per-iteration grouping. |
| `migration_replay` | High-evidence replay for Enterprise Script Archive, JMeter, HAR, and DevWeb migration review. |
| `browser_canary` | Low-density browser UX sentinel paired with protocol load. |
| `debug_trace` | Verbose troubleshooting for protocol onboarding and failed migrations. |
| `soak_stress` | Longer-running resource trend profile with conservative pacing and standard logging. |

## Continue-On-Error Policy

Continue-on-error is **enabled for every scenario, existing and new**, unless it
is explicitly disabled. `config.error_handling.continue_on_error` is tri-state:
an absent value is silence at that layer, and only a present `false` is an
opt-out. A plain boolean could not express this — `omitempty` erases `false` on
the wire — which is why the field is a nullable boolean end to end.

The controller resolves one value per script group, most specific layer first:

| Order | Layer | Wins when |
| --- | --- | --- |
| 1 | Script group runtime settings | The group sets `continue_on_error` explicitly. |
| 2 | Scenario runtime settings | The scenario sets it explicitly. |
| 3 | Script config | The script sets it explicitly — typically an Enterprise Script Archive import that carried `ContinueOnError=0` across from its source runtime settings. |
| 4 | Scenario default | Nothing above states an intent. The value is **enabled**. |

A group's `error_handling` override replaces the section as a whole, so an
override that sets only `max_retries` states nothing about continue-on-error and
still inherits the scenario value. Retries, backoff, and snapshot-on-error keep
whatever the override set.

### No Layer May State The Engine Default

`dsl.DefaultScriptConfig()` deliberately leaves `continue_on_error` unset. The
engine's own behavior is stop-on-error, but that is behavioral, not a value the
engine-defaults layer may publish: "apply runtime settings to groups"
materializes engine defaults -> script -> scenario -> source group and copies the
result onto the targets, so an explicit `false` at the bottom of that chain would
be written onto every target group as a genuine opt-out and would silently defeat
the policy. Surfaces that need a concrete value to display resolve the scenario
policy themselves rather than reading it from the engine layer.

For the same reason, a revision that reuses its already-compiled script resolves
the script layer from the immutable authoring base, not from the compiled copy —
the compiled copy carries the value a previous compile stamped into it, and
reading it back would report the script as the decision owner for a group that
inherited the scenario default.

### Conflicts Are Surfaced, Not Resolved

A more specific layer still wins at execution time — a per-group opt-out has to
mean something. Whenever the winning layer disagrees with the scenario-level
value, the divergence is recorded on the compiled group and reported in the test
run manifest under `continue_on_error`:

```json
{
  "continue_on_error": {
    "scenario_value": true,
    "scenario_explicit": false,
    "conflicts": [
      {
        "group_name": "search",
        "script_id": "script-2",
        "script_name": "Search",
        "effective": false,
        "source": "group",
        "detail": "continue-on-error conflict: group \"search\" runs disabled because the script group's runtime settings sets it, while the scenario has it enabled by default; the group setting wins"
      }
    ]
  }
}
```

Each conflict is also appended to the manifest's `warnings` list, and the
manifest card renders a Continue On Error section naming every diverging group.
`scenario_explicit: false` means the scenario inherited the enabled default
rather than choosing it. Manifests whose groups were compiled before this policy
existed carry no `continue_on_error` block rather than a guessed one.

## Streaming And Media Decision

Streaming/media playback settings (`mode`, `buffer_size_seconds`, `fixed_bitrate_kbps`, `bandwidth_estimation`) are `executed` for HTTP scripts. APEX Load maps imported playback mode, buffer, bitrate, and bandwidth-estimation settings into media-like response pacing so fixed bitrate playback, startup buffering, and adaptive bandwidth estimates affect action duration and transfer telemetry. The operational keys real VuGen writes in `[Streaming]` (`StreamTimeout`, `StreamRetryTime`, `StreamSeekMethod`) have no execution path and are classified `compatibility_only`; `StreamLog`/`SaveStreamSnapshot` are VuGen diagnostics and classify `non_applicable`.

## Real VuGen Key Coverage And The No-Silent-Drop Guarantee

The importer reads the section/key vocabulary real VuGen writes, not only APEX-native names:

| VuGen source | Destination |
| --- | --- |
| `[ModemSpeed]` `EnableModemSpeed`/`EnableCustomModemSpeed`/`ModemSpeed`/`CustomModemSpeed` (bits per second) | `config.web_runtime.network_simulation` (`max` when both toggles are off, `custom` + Kbps when one is on) |
| `[FILTERS]` `IncludeFiltersInList`/`ExcludeFiltersInList` | `config.web_runtime.download_filters` (`allow_list`/`block_list`; both lists populated fails to review) |
| `[Log]` `AutoLog` | `config.log.on_error_only` (JIT "send messages only when an error occurs") |
| `.usp` `RunLogicRunMode` | Preserved in `config.run_logic.block_scheduling` as `compatibility_only`; the engine does not consume that field. |
| `.usp` run-logic tree (`MercIniTreeSons`, `RunLogicObjectKind=Group`, per-block `RunLogicRunMode`/`RunLogicNumOfIterations`) | When it runs more than one action or any block: `config.run_logic.blocks`, which the engine executes (sequential, random, percentage; each step is tagged with its action in `metadata.run_logic_action`). A Random block reads a child key naming a percentage or weight; without one its children are picked uniformly (`run_logic_blocks` review note). |
| `.usp` `[Profile Actions]`/`RunLogicActionOrder` | Preserved in `config.run_logic.action_sequence` as `compatibility_only` (standard lifecycle vocabulary only; custom multi-action orders fail to review); the current engine uses its fixed init/action/teardown lifecycle. |
| `[Java]` `UseExternalJVM`/`ExternalJREPath` | `config.java_vuser.jdk_selection`/`jdk_home` (java_vuser scripts; non-applicable elsewhere) |
| `*_extra_arg_N` spill rows (e.g. `BrowserAcceptLanguage_extra_arg_2`) | The base value stays authoritative; divergent spill rows raise a `request_headers` review finding |
| `[JavaVM:Options]` `Java_VM_Params_extra_arg_N` | VuGen's history of earlier Additional VM Parameters values (`_extra_arg_1` repeats the active value). Not applied: only `Java_VM_Params` runs; a warning counts history rows that differ from it (`java_vm_parameter_history`, non-applicable) |

Every key of the **selected** cfg/usp receives an explicit per-key disposition — `mapped`, `compatibility_only`, or `non_applicable` — recorded at `metadata.import.preserved.runtime_setting_dispositions` and rendered read-only in the Script Editor's **Imported Source Runtime Settings** section. Unmapped-but-active settings roll up into a `runtime_unmapped` (`compatibility_only`) parity entry and inert/authoring rows into `runtime_non_applicable`, so unexecuted source settings lower the migration-readiness score instead of silently inflating it. The `.usr` `[TransactionsOrder]`/`[Transactions]` declarations are cross-checked against the transactions the converted source actually starts.

An imported iteration count (`.usp` `RunLogicNumOfIterations` → `config.run_logic.iterations`)
is preserved and `executed`, but it does not override the scenario schedule. Runs
are duration-driven, so a script-only per-VUser cap is dropped when the test is
compiled — otherwise that group's VUsers retire mid-run while the rest of the
scenario keeps loading, which is the same precedence LoadRunner Controller
applies. Set `iterations` on the scenario group or in scenario/group
`runtime_settings` to pin a fixed count; see
[ENTERPRISE_CONTRACTS.md](ENTERPRISE_CONTRACTS.md#schedule-authority-over-script-iteration-caps).

`block_scheduling` and `action_sequence` are migration evidence, not current
execution controls; `config.run_logic.blocks` is the executed form of run logic. An executable migration policy should include
`compatibility_only` in `migration_block_statuses`; this keeps imported random,
percentage, omitted-phase, or reordered lifecycle semantics review-gated until
they are replaced with behavior the engine executes.

## Java Vuser Java VM Settings

Imported or existing `java_vuser` scripts expose a protocol-scoped Java VM section. JDK selection/home, exact JVM argument tokens, and script-controlled path references to operator-provisioned precompiled artifacts are `executed`. Dedicated class loading is also `executed`: local and sidecar execution create one child class loader and Actions object per VUser session, retain them across init, action iterations, and end, and close them at teardown. APEX Load does not reproduce every LoadRunner JVM-reuse topology — VUser sessions remain isolated governed processes. `use_xbootclasspath` is `compatibility_only`: on supported Java 17+ runtimes it produces stable fallback evidence and uses the ordinary classpath; APEX Load never emits an `-Xbootclasspath` launcher option.

Execution remains operator-gated. A specified JDK is resolved only on the selected executor, must contain an executable Java 17+ launcher, and never falls back to an internal JDK. Distributed assignments run Java-specific preflight before commit so an unavailable runner, JDK, harness, classpath, or target class fails before VUsers are allocated. See `docs/PROTOCOL_SUPPORT.md` for the runtime and deployment contract.

## Protocol Credential Overrides

Database, Kafka SASL, Kafka OAuth and Event Hubs credentials each have two
fields: the value (`database.dsn`, `kafka.sasl_password`,
`kafka.oauth.client_secret`, `eventhubs.connection_string`) and a project
secret name (`database.dsn_secret`, `kafka.sasl_password_secret`,
`kafka.oauth.client_secret_ref`, `eventhubs.connection_string_secret`). A
scenario or group override that sets one of the two replaces the credential
source for that run: the other field from the script or a lower layer is
cleared. An override that lists both fields sets both as given, and a listed
field with no value clears only itself.

Two override fields take a narrower form than a script does:

- `kafka.oauth.token_url` must not carry a credential in its query; put the
  client secret in `kafka.oauth.client_secret` or
  `kafka.oauth.client_secret_ref`.
- `jms.tls.ca_cert_secret` accepts only a project secret name. A script may
  give a CA file path or inline PEM there; for an override, store the CA
  certificate as a project secret and name it.

`{{secret.NAME}}` references inside list-valued Appium capabilities (for
example `appium:args`) resolve at run time like references in capability
maps. A typed credential inside a capability list is refused; move it to a
named capability or use a reference.

## Evidence

- Real VuGen 24.3 golden fixture (full stock cfg/usp key surface) + completeness gate: `pkg/convert/enterprisearchive/runtime_vugen24_golden_test.go`
- Run-order classification and migration-policy gate: `pkg/convert/enterprisearchive/runtime_execution_fidelity_test.go`
- Per-key classification tables: `pkg/convert/enterprisearchive/runtime_disposition.go`
- Unified support matrix and presets: `pkg/api/runtime_settings_support.go`
- Runtime review, scenario/run gating, and JSON/CSV exports: `pkg/api/runtime_settings_review.go`
- Scenario validation coverage: `pkg/api/runtime_settings_support_test.go::TestScenarioRuntimeSettingsValidationSurfacesCompatibilityAndBlockers`
- Export coverage: `pkg/api/runtime_settings_support_test.go::TestRuntimeSettingsReportEndpointsExportScriptAndScenarioEvidence`
- Browser recorded-resource guard: `pkg/protocol/browser/browser_test.go::TestBrowserProtocolDownloadResourcesRecordedRequiresMetadata`
- Protocol snapshot/error evidence:
  - SOAP faults: `pkg/protocol/soap/soap_test.go`
  - gRPC status/snapshots: `pkg/protocol/grpc/grpc_test.go`
  - WebSocket receive/close/error frames: `pkg/protocol/websocket/websocket_test.go`
  - JMS broker/dead-letter diagnostics: `pkg/protocol/jms/jms_test.go`
  - Java-over-HTTP decode failures: `pkg/protocol/java_http/java_http_test.go`
- Java Vuser import and runtime evidence:
  - Canonical Java VM import: `pkg/convert/enterprisearchive/java_runtime_config_test.go`
  - JDK/VM argument/command enforcement: `pkg/javarunner`
  - Assignment-time preflight: `pkg/distributed/generatorrpc/runtime_preflight_test.go`

## Enterprise Archive Runtime Settings Reference

Maps Web HTTP/HTML source runtime settings from enterprise script archives to APEX Load fields and support status.

Code-owned source of truth: `pkg/convert/enterprisearchive/rts_support.go`. Published through `GET /api/v1/runtime-settings/support-matrix` and `GET /api/v1/scripts/import/enterprise-script-archive/support-matrix`.

**Status legend:** `Executed` — enforced at runtime. `Partial` — partial surface enforced. `Compatibility-only` — preserved/editable; no runtime semantics yet. `Non-applicable` — concept doesn't map to APEX Load architecture.

| Runtime-setting area | Source concept | APEX Load field | Status |
| --- | --- | --- | --- |
| Run Logic | Iterations | `config.run_logic.iterations` | Executed |
| Run Logic | Auto-transactions | `config.run_logic.auto_transactions` | Executed |
| Run Logic | Block scheduling | `config.run_logic.block_scheduling` | Compatibility-only |
| Run Logic | Blocks (sequential, random, percentage, nested, block iterations) | `config.run_logic.blocks` | Executed |
| Run Logic | Action sequence | `config.run_logic.action_sequence` | Compatibility-only |
| Pacing | Delay mode and bounds | `config.pacing.*` | Executed |
| Think Time | Ignore, multiplier, limit | `config.think_time.*` | Executed |
| Logging | Log level, error-only, extended options | `config.log.*` | Executed |
| Misc | Continue on error | `config.error_handling.continue_on_error` | Executed |
| Misc | Snapshot on error | `config.error_handling.snapshot_on_error` | Executed |
| Browser Emulation | Cache enabled | `config.browser.cache_enabled` | Executed |
| Browser Emulation | Cache URLs requiring content | `config.browser.cache_content_urls` | Executed |
| Browser Emulation | Check for newer versions | `config.browser.check_newer_versions` | Executed |
| Browser Emulation | New user each iteration | `config.browser.new_user_per_iteration` | Executed |
| Browser Emulation | Download resources = all/none/recorded | `config.browser.download_resources` | Executed |
| Browser Emulation | User agent | `config.browser.user_agent`, `config.http.user_agent` | Executed |
| Browser Emulation | Accept-Language / Accept-Encoding | `config.http.accept_language`, `config.http.accept_encoding` | Executed |
| Proxy | Proxy mode and custom proxy | `config.http.proxy_mode`, `config.http.proxy.*` | Executed |
| Additional Attributes | Arbitrary RTS name/value metadata | `config.web_runtime.additional_attributes` | Compatibility-only |
| Download Filters | Allow list / block list hosts | `config.web_runtime.download_filters.*` | Executed |
| Content Check | Global required/forbidden text checks | `config.web_runtime.content_checks[]` | Executed |
| Network Speed Simulation | Preset and custom bandwidth/latency | `config.web_runtime.network_simulation.*` | Executed |
| Streaming | Adaptive vs fixed mode, buffer, bitrate, bandwidth estimation | `config.web_runtime.streaming.*` | Executed |
| Data Formatting | Auto-detect DFEs, transform chain | `config.web_runtime.data_formatting.*` | Executed |
| Replay engine mode | WinInet / process-vs-thread | N/A | Non-applicable |

**Java runtime settings:** Java-over-HTTP transport settings map to `pkg/protocol/http` fields. For governed `java_vuser` scripts, JDK selection/home, exact JVM argument tokens, and script-controlled path references to operator-provisioned precompiled artifacts map to `config.java_vuser.*` and execute after generator-local preflight. Dedicated user-class loading is partial parity. The legacy Xboot checkbox is preserved as compatibility-only metadata and warning evidence on Java 17+; APEX Load does not emit an `-Xbootclasspath` flag. Runner enablement, harness, work directory, shared classpath, and process capacity remain operator-owned. Multithreading concepts are non-applicable to Go-native protocols — APEX Load uses goroutines — while each Java runner process is separately capacity-bounded.

**Web Services (SOAP) RTS:** WSDL definitions map to `pkg/protocol/soap`. WS-Security configurations map to automated header management in the Go engine. Transport-level settings (proxy, HTTP version, keep-alive, timeouts, SOAP fault content check) map to standard HTTP protocol config.

**Intentional caveats:**
- `iterations` is subject to scenario-schedule authority: a duration-driven scenario ignores a script-only per-VUser cap (imported RTS iteration counts included) so no group retires before the schedule ends, exactly as LoadRunner Controller does. Set iterations on the scenario or group to pin a fixed count. See [ENTERPRISE_CONTRACTS.md](ENTERPRISE_CONTRACTS.md#schedule-authority-over-script-iteration-caps).
- `download_resources = recorded` depends on recorded-resource URL metadata in the import/recording flow.
- Streaming/media settings execute at HTTP response pacing level; no full browser media player.
- DFE parity is bounded to APEX Load's supported HTTP response transform chain.
- Logging parity is scoped to APEX Load's trace envelope, not byte-for-byte VuGen log formatting.

---
