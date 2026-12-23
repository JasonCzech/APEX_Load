# Runtime Settings Parity

This is the W3 evidence record for runtime settings parity across APEX Load's current Web/API, browser, and migration workflows.

## API Contract

| Endpoint | Purpose |
| --- | --- |
| `GET /api/v1/runtime-settings/support-matrix` | Unified runtime setting matrix across HTTP, browser, SOAP, Java-over-HTTP, WebSocket, gRPC, JMS, DevWeb, HAR, JMeter, and Enterprise Script Archive Web HTTP/HTML. |
| `GET /api/v1/scripts/{id}/runtime-settings/report?format=json\|csv` | Script-level runtime setting parity export for migration review and support handoff. |
| `GET /api/v1/scenarios/{id}/runtime-settings/report?format=json\|csv` | Scenario-level runtime setting parity export after scenario/runtime overrides are applied. |
| `GET /api/v1/dsl/config-catalog?scope=import\|author\|debug\|scenario&protocol=...` | The config catalog: every runtime setting's path, group, type, unit, options, bounds and default, filtered by scope and protocol, plus the controller's `capabilities` (`runtime_overrides_partial` when it applies [partial override rows](#runtime-override-rows)). |
| `GET /api/v1/scripts/import/settings/fields?protocol=...` | The import-scope catalog rows the import review edits, with the category each is filed under. |

`POST /api/v1/scenarios/validate-load-model`, `POST /api/v1/tests/estimate`, `POST /api/v1/scenarios`, and `POST /api/v1/tests` use the same runtime review contract. Compatibility-only settings are surfaced as review warnings; settings that would silently mislead execution, such as browser `download_resources=recorded` without recorded-resource metadata, block save/run.

Stored override paths: scenario, group, run and plan entry rows list the paths they override in `override_fields`, and every write path validates them. Renaming or removing a `ScriptConfig` JSON tag (or a map or section an override path names) therefore needs either an alias in `normalizeOneRuntimeOverrideField` (`pkg/api/runtime_overrides.go`) or a row migration in the same release: a stored row that still lists the old path otherwise makes its scenario refuse to run (`runtime_settings_issues`) until its runtime settings are saved again, and the runtime settings editor offers to remove the path. Until then a rewrite of the scenario for another reason keeps such a row as stored; the [runbook](ENTERPRISE_PLATFORM_RUNBOOK.md) lists which writes keep it and which replace it.

## Runtime Override Rows

A runtime override row is one `runtime_settings` object: the `config`
sections a layer above the script changes, plus `env`, `redaction_rules` and
`override_fields`. This section is the reference for every place a row is
written; the API, CI/CD, debugger and user guides, the OpenAPI description of
`override_fields` and the MCP tool descriptions point here.

### Where rows are written

| Row | Written as | Applies |
| --- | --- | --- |
| Scenario root | `runtime_settings` on `POST /api/v1/scenarios` and `PUT /api/v1/scenarios/{id}` | To every group of the scenario. |
| Scenario group | `groups[].runtime_settings` on the same routes | To that group, over the scenario root. |
| Run | `runtime_settings` and `groups[].runtime_settings` on `POST /api/v1/tests` (`apexctl run --runtime-overrides` sends the root row) | A row the request gives replaces the scenario's row at that place for this run; one it leaves out is copied from the scenario. |
| Execution plan entry | `entries[].runtime_overrides` on `POST /api/v1/execution-plans` and `PUT /api/v1/execution-plans/{id}` | Merged onto the scenario root for the entry's run (see [layer order](#layer-order)). |
| Debug or replay session | `runtime_overrides` on the replay, debug and browser replay start routes | To an execution-only copy of the script for that session; the script is never changed. |

Command Center edits of a run that has not started
(`PATCH /api/v1/tests/{id}/groups/{group}/runtime-settings`) change one
group's row too, but take their own `fields` list of top-level settings and
refuse `env` and `redaction_rules`.

### Unknown keys are refused

Every write of a row refuses a key inside it that no runtime setting reads,
at any depth, with a 400 naming its JSON path, for example
`unknown runtime settings key groups[0].runtime_settings.kafka.sasl`. This
covers scenario create and save (the root and each group row, keyed creates
and authoring saves included), run create, its estimate and preflight, a
run created on a remote controller (`POST /api/v1/remotes/{id}/runs`, checked
before anything is sent to the remote), the Command Center group edit, and
execution plan entries (`entry 1 (...):
unknown runtime settings key runtime_overrides.http.reqest_timeout`); debug
and replay starts decode their row strictly the same way. Before, decoding
dropped such a key and the write succeeded, so a credential or setting sent
under a wrong name was lost without a word. Key names match as the controller
reads them (any letter case), and keys of `http.quic` keep their own rule
(kept and reported by validation). The rest of a request body stays tolerant
of unknown keys. Stored rows are read leniently as before; a plan update may
send back a key a stored entry row for the same scenario already carries, but
not a new one, and not one only another scenario's entry carries.
"Apply to groups" takes setting names, not a row, and refuses a name no
runtime setting has. `dashboard/src/components/runtimeSettingsKeys.fixture.json`
(generated by a pkg/api test) lists the accepted key paths, and a dashboard
test checks that the rows it builds use only those.

### Layer order

From lowest to highest: engine defaults, the script's `config`, the scenario
(or run) root row, then the group row. A plan entry row is merged onto the
scenario root first and that result is the run's root row, so a group's own
row still wins for its group where it sets a value. A debug or replay session
row applies over the script, and the explicit start fields (`iterations`,
`ignore_think_time`, `continue_on_error`) win over it.

When both rows of a pair are v1 rows, they combine the way a v1 row applies
over the script (see v1 rows below): a section the upper row gives replaces
the lower row's section, except that `web_runtime`, `java_vuser`, the compact
`browser` block and `log` (`redact_run_evidence`) merge, `env` merges key by
key, a non-empty `base_url` replaces the lower one, and the upper row's
`redaction_rules` replace the lower row's. When either row has
`override_fields`, the rows combine path by path: every upper path applies, a
lower path the upper row does not cover is kept, and a v1 row counts as
listing each section it gives.

### v1 rows: empty or omitted override_fields

A row without `override_fields` is a v1 row, the shape every row had before
partial rows and the shape a client gets when it leaves the list out. Each
section it gives replaces the lower layer's section whole: a v1 row
`{"http": {"request_timeout_ms": 5000}}` also drops the script's default
headers, auth, TLS and proxy for that run. These parts merge instead:

- `web_runtime`: each sub-setting that carries a value (`source_ips`,
  `network_profiles`, `content_checks`, `network_simulation` and the rest)
  replaces only itself.
- `java_vuser`: only the fields the section sets apply.
- The compact `browser` block (`headless`, `device_profile`, `touch_mode`,
  `orientation`): only the fields it sets apply. `browser_config` is the whole
  browser section, replaces it, and wins when both are sent.
- `env`: each key given replaces that `{{env.KEY}}` value; other keys keep
  theirs.
- `base_url`: a non-empty value replaces the script's.
- `log`: a section that leaves `redact_run_evidence` unset keeps the lower
  layer's value.
- `iterations`, `log_level` and `auto_transactions` are single-field aliases
  for `run_logic.iterations`, `log.level` and `run_logic.auto_transactions`,
  ignored when the row also gives that section.
- `redaction_rules` add run redaction rules.

In these merged parts a zero or omitted value keeps the lower layer's value,
so a v1 row cannot clear one; list the path in `override_fields` instead.
Stored v1 rows keep these semantics; nothing converts them.

### Partial rows: override_fields lists paths

With a non-empty `override_fields`, only the listed paths apply, each over the
layers below it; everything else keeps the lower layer's value. The dashboard
editors, apexctl and the MCP agents write partial rows.

Paths:

- A path names `config` keys as the script spells them: a section
  (`think_time`), a field (`http.request_timeout_ms`) or a nested field
  (`http.proxy.url`). The `config.` prefix is optional, and field names match
  in any letter case and are stored in their canonical form.
- Sections: `base_url`, `results`, `websocket`, `pacing`, `think_time`,
  `error_handling`, `transaction_sla`, `log`, `run_logic`, `http`, `web_runtime`, `soap`,
  `browser`, `browser_emulation`, `java_vuser`, `env`, `redaction_rules`, and
  the protocol sections `kafka`, `jms`, `eventhubs`, `grpc`, `database`,
  `network`, `appium` and `java_http`.
- Aliases: `iterations` is `run_logic.iterations`, `log_level` is `log.level`,
  `auto_transactions` is `run_logic.auto_transactions`, and `browser_config`
  (or `browser_config.FIELD`) is `browser` (or `browser.FIELD`).
- Map keys: after a map-valued field (`http.default_headers`,
  `transaction_sla.transactions`, `kafka.properties`, `grpc.metadata`, `appium.capabilities`, ...) the rest of
  the path is one key, kept exactly as written, dots included:
  `kafka.properties.ssl.endpoint.identification.algorithm`. `env.KEY` names
  one environment value; env names are case-sensitive.
- `java_vuser.FIELD` takes one level (`java_vuser.classpath`). A listed
  `java_vuser` applies only the fields its section sets, and clears them all
  when the row has no `java_vuser` section.
- A listed `browser` applies the whole `browser_config` section when the row
  sends one; with only the compact `browser` block it applies the fields that
  block sets.
- A path covers the paths under it by whole segments (`http.proxy` covers
  `http.proxy.url`, not `http.proxy_mode`), and a map key covers only itself,
  never a longer dotted key.

Rules:

- A listed path the row gives no value clears what a lower layer sets there,
  so `{"override_fields": ["http.proxy"]}` runs without the script's proxy.
  One exception: a listed `websocket.reconnect` with no value turns
  reconnect off rather than clearing it to the default. Reconnect was once a
  plain boolean that dropped `false`, so rows stored then keep the path
  without a value to mean Disabled; send `true` or `false` to choose.
- A listed `env.KEY` needs an `env` entry for `KEY` (the lookup is exact, so
  `env.Region` does not answer `env.REGION`). Every write refuses a row
  without one with 400, naming where the row is: scenario and group rows,
  run create, estimate and preflight, Command Center group edits, plan entry
  rows, and debug and replay session starts. Library import (and the archive
  import and remote pull that share it) refuses such a scenario item instead
  of writing a value for it: the import answers 409 with a conflict naming
  the item and the row (`groups[0].runtime_settings: override_fields lists
  ...`), and the whole import is rolled back, so nothing in the bundle (its
  scripts, data pools and other scenarios included) is stored. Other listed paths with no value
  clear to an engine default, but an env template has none, so a missing
  entry is far more often a forgotten value. Send `""` to clear it on
  purpose. A row stored before this rule still runs (the run blanks the
  value), a plan update may send such a stored entry row back unchanged, and
  the dashboard saves it with an explicit empty value. apexctl refuses such
  runtime overrides before uploading anything (exit 2).
- A value at a path the list does not name is ignored and not stored. The
  write still succeeds, and scenario create and save responses and run create
  responses name each such path in `ignored_runtime_fields` (for example
  `groups[0].runtime_settings.think_time.type`).
- Implicit paths: a row's `env` applies whole when no `env` path is listed,
  `redaction_rules` always apply when present, and the compact aliases
  (`iterations`, `log_level`, `auto_transactions`, the compact `browser`
  block) imply their own paths. A `run_logic.iterations` inside a `run_logic`
  section is not implied; list it.
- An unknown path is refused with 400
  (`invalid override_fields: unknown runtime override field "..."`), as is a
  row with more than 1,000 paths and any new row that names
  `browser.har_artifact_dir`, which the controller manages. Runs, debug and
  replay sessions always write HAR files to the managed directory. A scenario
  row stored before this rule that names the path re-saves unchanged: the save
  (and an apply to groups) stores the row without it.
- `soap` and the protocol sections apply only to scripts of that protocol; for
  another protocol they are inert and the row keeps them. The same holds for
  the shared sections a protocol does not read: `browser_config` (and the
  compact `browser` block) for every script except browser scripts;
  `web_runtime` and `browser_emulation` for scripts outside the HTTP family
  (`http`, `soap`, `java_http`) and browser; and `http` for messaging,
  database, network, Appium and Java VUser scripts (WebSocket and gRPC scripts
  read its default headers, user agent and auth). A run compiles them out of
  that script's config.
- Setting one half of a credential pair replaces the credential source; see
  [Protocol Credential Overrides](#protocol-credential-overrides).

### Example

Script `config.http` sets `request_timeout_ms: 30000`, default headers, basic
auth and a proxy.

| Row | Run's `http` |
| --- | --- |
| `{"http": {"request_timeout_ms": 5000}}` (v1) | Only `request_timeout_ms: 5000`; headers, auth and proxy are gone. |
| `{"override_fields": ["http.request_timeout_ms"], "http": {"request_timeout_ms": 5000}}` | `request_timeout_ms: 5000`; headers, auth and proxy kept. |
| `{"override_fields": ["http.proxy"]}` | The script's settings without the proxy. |
| `{"override_fields": ["think_time.type"], "think_time": {"type": "none"}, "http": {"request_timeout_ms": 5000}}` | The script's `http` unchanged; the write reports `runtime_settings.http.request_timeout_ms` in `ignored_runtime_fields`. |

### Credentials in rows

Nothing a script holds is a secret, but a credential typed into a row is: a
typed password, token, URL credential or credential-shaped header or env
value in a scenario or run row is stored as a controller-sealed run secret and
reads back masked, and one in a session row is resolved as a secret for that
session only. A service account or CI identity cannot create
those secrets, so it must reference a project secret with `{{secret.NAME}}`.
Execution plan entries accept only `{{secret.NAME}}` references at credential
places. A scenario or group save, run create or revision, or Command Center
group edit that echoes a `[REDACTED]` value read back from a masked row keeps
the credential saved at that place, and refuses it when nothing is saved there
(the group, its script or the key changed, or the row was copied into a new
scenario that does not name its source). A scenario create
(`POST /api/v1/scenarios`) that names the scenario it copies in
`source_scenario_id` restores each echoed `[REDACTED]` value from the source's
row of the same group (same script and name) or its scenario-wide row, so the
copy keeps the source's stored credentials; a masked value the source has no
credential for at that place is refused. The source and every script of the
copy must be in the same project; the field is ignored on an update and never
stored. If a credential the copy restores is retired while the copy is saved
(another controller replaced it or deleted the source), the copy is refused
with a 409 conflict and is not stored: copy it again from the source as it is
now. A reference the source already holds with no stored value is copied as
it is, and runs of either fail closed until it is entered again. Execution
plan entry rows and runs apexctl creates refuse a `[REDACTED]` value: they have
no saved credential to keep. Every write refuses a reserved
`{{secret.APEX_RUNTIME_OVERRIDE_*}}` reference.

### Finding paths

`GET /api/v1/dsl/config-catalog?scope=scenario` lists every path a scenario,
group, run or plan entry row may set, and `?scope=debug` the paths a session
row may set; add `&protocol=` to narrow either to one script protocol. A
client can check `capabilities` for `runtime_overrides_partial` before it
sends a partial row: a controller without it reads the row as v1. The MCP
`dsl_config_catalog` tool returns the same document.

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

A group's v1 `error_handling` override (one without `override_fields`)
replaces the section as a whole; a partial override applies only the
`error_handling` paths it lists (see [Runtime Override Rows](#runtime-override-rows)).
Either way, an override that sets only `max_retries` states nothing about
continue-on-error and still inherits the scenario value. Retries, backoff, and
snapshot-on-error keep whatever the override set.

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

## Scope Decisions

These limits are deliberate and tested. Changing one is a product decision,
not a fix.

### apexctl runtime overrides need the controller

`apexctl run --runtime-overrides` and `--runtime-overrides-file` apply only to
a controller run (`--api`). The controller applies the row, v1 or with
`override_fields`, to the run it creates. apexctl has no copy of that code
(`cmd/apexctl` may not import `pkg/api`), so a local run refuses the flags with
exit code 2 instead of applying part of the row. A local run changes settings
with `--env`, `--base-url` or a script edit. `apexctl ci run`, in either
execution mode, takes no runtime overrides: it runs the script as given and
refuses the flags, naming `apexctl run --api`, without repeating their value.
The other controller-only run flags (`--telemetry-policy`, `--browser-policy`,
`--journey-policy`) follow the same rule.

### apexctl console text follows the run evidence setting

`config.log.redact_run_evidence` governs the text apexctl prints itself the
same way it governs run evidence: error and warning lines, the `Starting test`
line, `apexctl script validate` and `apexctl script explain` output,
`apexctl ci run` error messages, and the suite and script names in apexctl's
JUnit report. In both modes a credential `key=value` pair, URL userinfo or a
query credential in that text shows as `[REDACTED]`, as in run evidence text.
With the setting on, exact script literals and credential-like `--env` values
are also hidden wherever they appear, and so is any JWT or high-entropy token.
With it off, such a value printed bare is shown as written. As everywhere,
secret-store values are always hidden, and so are runtime override credentials. When
apexctl has no parsed script to read the setting from (the script file is not
valid JSON, for example), it keeps the full scrub.

### Run logic blocks are edited in the script

The scenario runtime settings editor shows `run_logic.blocks` as a read-only
summary of the effective blocks. Blocks name the script's own actions, and a
scenario or group row can apply to groups that run different scripts, so a row
cannot edit them safely. Edit blocks in the script's Run Logic. A row that
already carries a blocks value (one written through the API, for example) keeps
it, and the editor can reset it. The other run logic fields, such as
`run_logic.termination_mode` and `run_logic.max_in_flight`, stay editable.
Apply to groups never copies `run_logic.blocks`, `run_logic.action_sequence`
or `run_logic.block_scheduling` onto another group. A target that receives a
run logic section is written as the equivalent partial row (a whole-section row
lists every path of each section it carries) with those three fields
unlisted, so the target's script supplies them at run time and later script
edits still apply; a value the target's own row already set is kept. Its other
run logic fields copy as usual.

### New Test run defaults are quick-edit cards

Global run settings in New Test offers quick-edit cards for the settings most
runs change: duration (or completion), iterations, log level, auto
transactions, pacing, think time, continue on error, snapshot on error, script
shakeout and resource baseline. The full runtime settings editor
(**All runtime settings**) opens per group from that group's dialog, and shows
the run defaults as inherited. A run-wide setting outside the cards, such as a
request timeout, TLS or SOAP fault handling, goes in the scenario's runtime
defaults or in each group's run overrides.

## Network Speed Simulation

`config.web_runtime.network_simulation` shapes HTTP connections and emulates the
network in Chromium browsers. Presets come from one table
(`httpcontract.NetworkPresetNames`), which validation, the catalog, HTTP shaping
and browser emulation all read:

| Preset | Download kbps | Upload kbps | Latency ms |
| --- | --- | --- | --- |
| `56k` | 56 | 56 | 120 |
| `dsl` | 1,536 | 1,536 | 50 |
| `t1` | 1,544 | 1,544 | 20 |
| `10mbps` | 10,240 | 10,240 | 5 |
| `3g` | 1,600 | 768 | 150 |
| `4g` | 9,000 | 9,000 | 85 |
| `lte` | 12,000 | 12,000 | 35 |
| `5g_sub6` | 100,000 | 20,000 | 20 |
| `5g_mmwave` | 1,000,000 | 50,000 | 10 |
| `fiber` | 1,000,000 | 1,000,000 | 2 |

- Custom mode takes `bandwidth_kbps` for both directions; `download_kbps` and
  `upload_kbps` each win over it for their own direction. HTTP preset mode uses
  the preset's numbers and ignores explicit values. Browser emulation keeps any
  explicit rate or latency over the preset, direction by direction, so values
  left in a block (or inherited) when it switches to a preset still change what
  a browser runs; clear them to run the preset as listed.
- Rates apply **per connection and per direction**, not per VUser: a VUser with
  six HTTP/1.1 connections can move six times the preset rate in total.
- HTTP adds the latency once on the request and once on the response, so a
  request and its response wait about twice the value. Chromium receives it as
  the CDP `latency` value, a single minimum per request, so a browser waits
  about the value once. `4g` was an undocumented browser alias
  of `10mbps`; it is now a real preset with the values above.
- Values layer one by one in network-profile mix rows and in scenario or group
  overrides that list their fields (the dashboard's): a `download_kbps` or
  `upload_kbps` set at the script level still wins over a lower layer's
  `bandwidth_kbps`. To change a direction the script sets, set that direction in
  the row or override. An override row that does not list its fields (an older
  or compact API row) replaces `network_simulation` as a whole.
- Generators advertise `network_links_v1` when they resolve the `3g` to `fiber`
  presets and shape each direction. A group whose effective settings (script,
  network-profile mix rows, scenario or group overrides) name one of those
  presets or set `download_kbps` or `upload_kbps` is placed only on such
  generators; an older generator would refuse the preset or silently ignore the
  direction rates. Values count only where their mode applies them: in preset
  mode a new preset or a direction rate, in custom mode a direction rate (not a
  preset left over from preset mode), in max mode nothing. A network-profile
  row naming a new preset counts in any mode, because an older generator
  refuses the row. Evacuation moves such a group only to a surviving generator
  that advertises `network_links_v1` (and every other feature the group
  needs), and refuses the evacuation when none does. The four older presets and
  `bandwidth_kbps` alone run on any generator.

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
| Network Speed Simulation | Preset (including 3G, 4G, LTE, 5G and fiber) and custom bandwidth/latency, with separate download and upload rates | `config.web_runtime.network_simulation.*` | Executed |
| Streaming | Adaptive vs fixed mode, buffer, bitrate, bandwidth estimation | `config.web_runtime.streaming.*` | Executed |
| Data Formatting | Auto-detect DFEs, transform chain | `config.web_runtime.data_formatting.*` | Executed |
| Replay engine mode | WinInet / process-vs-thread | N/A | Non-applicable |

**Java runtime settings:** Java-over-HTTP transport settings map to `pkg/protocol/http` fields. For governed `java_vuser` scripts, JDK selection/home, exact JVM argument tokens, and script-controlled path references to operator-provisioned precompiled artifacts map to `config.java_vuser.*` and execute after generator-local preflight. Dedicated user-class loading is partial parity. The legacy Xboot checkbox is preserved as compatibility-only metadata and warning evidence on Java 17+; APEX Load does not emit an `-Xbootclasspath` flag. Runner enablement, harness, work directory, shared classpath, and process capacity remain operator-owned. Multithreading concepts are non-applicable to Go-native protocols — APEX Load uses goroutines — while each Java runner process is separately capacity-bounded.

**Web Services (SOAP) RTS:** WSDL definitions map to `pkg/protocol/soap`. WS-Security configurations map to automated header management in the Go engine. Transport-level settings (proxy, HTTP version, keep-alive, timeouts, SOAP fault content check) map to standard HTTP protocol config.

**Intentional caveats:**
- `iterations` is subject to scenario-schedule authority: a duration-driven scenario ignores a script-only per-VUser cap (imported RTS iteration counts included) so no group retires before the schedule ends, exactly as LoadRunner Controller does. Set iterations on the scenario or group to pin a fixed count. See [ENTERPRISE_CONTRACTS.md](ENTERPRISE_CONTRACTS.md#schedule-authority-over-script-iteration-caps).
- `transaction_sla` separates script-owned per-transaction response-time SLAs (`default_threshold_ms`, `default_required_met_pct`, `transactions.<name>`) from existing runtime sections so stored v1 whole-section overrides never wipe script SLAs. At compile time the controller freezes per-field resolution (`group_override` > `scenario_override` > `script` > `group_default` > legacy group blanket > `scenario_default` > legacy scenario blanket > `script_default` > built-in 95%; `disabled` decided by the most specific layer naming the transaction), while partial `transaction_sla.transactions.<name>` paths merge field-by-field and a listed path with no entry clears only that row's override.
- `download_resources = recorded` depends on recorded-resource URL metadata in the import/recording flow.
- Streaming/media settings execute at HTTP response pacing level; no full browser media player.
- DFE parity is bounded to APEX Load's supported HTTP response transform chain.
- Logging parity is scoped to APEX Load's trace envelope, not byte-for-byte VuGen log formatting.

---
