import { DEVICE_OBSERVER_MAX_VUSERS, OBSERVER_MAX_VUSERS } from './observerGroupModel'
import type { SelectedSettingTarget } from './settingsHelpCatalog'

export type ParsedSelectedScenarioField =
  | { kind: 'runtime-config'; path: string; rawKey: string }
  | { kind: 'scenario-field'; key: string; rowIndex?: number }

export const RUNTIME_CONFIG_SELECTION_PREFIX = 'runtime-config:'

export function parseSelectedScenarioField(
  target: SelectedSettingTarget | null | undefined,
): ParsedSelectedScenarioField | null {
  if (!target?.key) return null
  if (target.key.startsWith(RUNTIME_CONFIG_SELECTION_PREFIX)) {
    const path = target.key.slice(RUNTIME_CONFIG_SELECTION_PREFIX.length).replace(/^config\./, '')
    if (!path) return null
    return { kind: 'runtime-config', path, rawKey: target.key }
  }
  return { kind: 'scenario-field', key: target.key, rowIndex: target.rowIndex }
}

export interface ScenarioFieldHelpOption {
  value: string
  label: string
  description: string
}

export interface ScenarioFieldHelpEntry {
  key: string
  label: string
  scopeLabel: string
  whatItDoes: string
  implications?: string
  bounds?: string
  defaultValue?: string
  options?: readonly ScenarioFieldHelpOption[]
}

/**
 * Scenario-override reference guidance relocated out of narrow inline cells
 * in Runtime settings when the companion rail is open. Keyed by catalog path
 * without the leading `config.` prefix.
 */
export const RUNTIME_CONFIG_EXTRA_NOTES: Readonly<Record<string, string>> = {
  'pacing.type': 'TPS sets the group iteration rate, not HTTP requests per second. Open workloads schedule arrivals; closed workloads share a limiter across VUsers.',
  'pacing.arrival_process': 'Arrival process, arrival seed, burstiness and rate stages apply only when Run logic uses the open arrival-rate workload model.',
  'pacing.burstiness': 'Shapes burstiness above 1.0 or smoothing below 1.0 under Poisson/gamma open-workload arrivals.',
  'pacing.quota.tpm': 'Applies in every pacing mode, and only to LLM actions (llm_request steps and HTTP steps marked with params.llm, llm_dialect or stream_profile).',
  'pacing.quota.rpm': 'Applies in every pacing mode, and only to LLM actions (llm_request steps and HTTP steps marked with params.llm, llm_dialect or stream_profile).',
  'run_logic.block_scheduling': 'Preserved from the script source as read-only metadata; run logic blocks control actual execution order. Values other than sequential disable Java shared-JVM pooling.',
  'run_logic.action_sequence': 'Preserved from the script source as read-only metadata; it does not alter execution order. On Java VUsers, a non-empty sequence disables shared-JVM pooling.',
  'run_logic.blocks': 'Run logic blocks are read-only inside Scenario Builder; edit block order and nested loop counts in the script editor.',
  'run_logic.termination_mode': 'Iteration termination requires positive per-VUser iterations, a closed workload model, and no global iterations or max transactions. Individual VUsers stop after completing their iterations while the scenario ends on its own termination policy.',
  'think_time.max_ms': 'In exponential mode, draws stop at 4× this base bound before the multiplier and hard limit cap apply.',
  'think_time.ignore': 'Bypass scripted think-time pauses across actions.',
  'error_handling.retry_on': 'No ticked condition means no filter: every failed step is retried, including 4xx and assertion failures. Set Max retries to 0 to disable retries.',
  'log.extended_options': 'Extended log options increase captured detail on logged steps: Parameter substitution, Result data, Full trace, and HTTP/protocol Headers.',
  'results.property_analytics': 'Promote only non-sensitive categories. Approved values are retained as labels; other values aggregate into "other" and absent extractions into "missing". Maximum 4 properties and 16 categories each.',
  'results.message_detail.mode': 'Controls per-step capture budgets (response bodies, request/response headers, websocket/gRPC messages, error snapshots) retained for diagnostics.',
  'http.version': 'Inherit uses the next configured layer; an empty effective value auto-negotiates. Explicit versions are exact, and required HTTP/2 never falls back to HTTP/1.1.',
  'http.quic.handshake_timeout_ms': 'Applies only when HTTP/3 (auto+h3 or 3) is active. Request timeout still bounds the overall request.',
  'http.quic.max_idle_timeout_ms': 'Applies only when HTTP/3 (auto+h3 or 3) is active; closes idle QUIC connections after this duration.',
  'http.quic.keep_alive_ms': 'PING interval keeping NAT bindings open on HTTP/3 connections; 0 turns keep-alive off.',
  'http.quic.broken_ttl_ms': 'How long auto+h3 keeps an origin on TCP after a QUIC failure; 0 retries QUIC on every request.',
  'http.quic.alt_svc_cache': 'Controls whether Alt-Svc HTTP/3 upgrades are remembered per VUser or forgotten between iterations.',
  'http.tls.insecure_skip_verify': 'Skips TLS server certificate verification against targets. Use strictly against isolated test environments.',
  'http.ip_version': 'Controls outgoing TCP address family selection (auto, IPv4, IPv6), including connections through HTTP proxies.',
  'http.dns_cache': 'Per-VUser DNS cache entries expire after 60 seconds; operating-system resolver caches remain independent.',
  'http.page_timeout_ms': 'Covers the top-level request, redirects, and embedded resources. Zero disables this additional deadline.',
  'http.http_errors_as_warnings': 'Records 4xx/5xx HTTP status codes as warnings while preserving explicit assertion failures.',
  'http.legacy_html_checks': 'Legacy HTML checks affect imported LoadRunner HTML check rules only.',
  'http.aura_recorded_failures': 'Applies to imported Aura actions that failed in the recording: fail explicitly or pass if ending in the recorded state.',
  'http.cache_excluded_mime_types': 'Enter one exact MIME type per line; requires browser cache simulation to take effect.',
  'http.html_excluded_mime_types': 'Enter one exact MIME type per line; requires HTML resource downloading to be active.',
  'browser_emulation.cache.new_user_each_iteration': 'Clears both learned cookies and simulated browser cache before each new iteration.',
  'soap.namespaces': 'Scenario overrides merge added prefixes over each script’s namespaces unless the layer replaces the entire map.',
  'soap.ws_security.timestamp.ttl_seconds': 'Leave empty to inherit (300 s default when enabled); choose Not sent to suppress the timestamp header.',
  'java_vuser.jdk_home': 'Must point to a pre-installed JDK 17+ home already present on the assigned runner.',
  'java_vuser.additional_vm_parameters': 'Each line is one exact JVM argument token. Argfiles, agents, native hooks, custom loaders, and command-triggering hooks are rejected.',
  'java_vuser.jvm_sharing': 'Shared JVMs pack thousands of Java VUsers per generator (requires Java 17/21, jar-only classpath, sequential block scheduling, no native code). LoadRunner threads need operator opt-in and script re-approval.',
  'java_vuser.skip_parameter_evaluation': 'Skips automatic data-source and parameter snapshotting before Java actions; explicitly authored parameters remain delivered.',
  'java_vuser.classpath': 'Paths load in listed order from assigned runners unless an attached JAR asset overrides an entry.',
}

/**
 * Fallback contextual help for composite or boolean-presence Runtime settings
 * controls whose inline guidance is hidden under the companion rail even though
 * their override key is not a leaf row in `RUNTIME_CONFIG_FIELDS`.
 */
export const RUNTIME_UNCATALOGED_FIELD_HELP: Readonly<Record<string, ScenarioFieldHelpEntry>> = {
  env: {
    key: 'env',
    label: 'Environment variables',
    scopeLabel: 'Scenario defaults / Group override',
    whatItDoes: 'Merges named environment variables exposed to scripts as {{env.NAME}} without replacing sibling keys.',
    implications: 'Names are case-sensitive. Credential-named variables must reference {{secret.NAME}} project secrets (typed literals are refused). Removing an inherited variable runs it empty for this layer.',
    defaultValue: 'Inherited (script environment)',
  },
  redaction_rules: {
    key: 'redaction_rules',
    label: 'Redaction rules',
    scopeLabel: 'Scenario defaults / Group override',
    whatItDoes: 'Defines RE2 regular expressions matching request and response values to mask sensitive tokens before run evidence is written.',
    implications: 'Configured patterns replace inherited redaction rules for this layer. Keep patterns specific so replay overhead remains bounded.',
    defaultValue: 'Inherited (script / system defaults)',
  },
  'soap.ws_security.timestamp': {
    key: 'soap.ws_security.timestamp',
    label: 'Send WS-Security timestamp',
    scopeLabel: 'Scenario defaults / Group override',
    whatItDoes: 'Controls whether SOAP requests include a generated wsu:Timestamp WS-Security header.',
    implications: 'When enabled, the timestamp uses the TTL override or the default 300 s window. Choosing Not sent suppresses wsu:Timestamp even if an inherited layer enabled it.',
    defaultValue: 'Inherit',
    options: [
      { value: '', label: 'Inherit', description: 'Follow the parent layer or script WS-Security timestamp setting.' },
      { value: 'true', label: 'Sent', description: 'Generate a wsu:Timestamp header on SOAP requests (300 s default TTL).' },
      { value: 'false', label: 'Not sent', description: 'Suppress the wsu:Timestamp header even when inherited layers send one.' },
    ],
  },
}

export const SCENARIO_FIELD_HELP: Readonly<Record<string, ScenarioFieldHelpEntry>> = {
  'scenario.name': {
    key: 'scenario.name',
    label: 'Scenario name',
    scopeLabel: 'Scenario',
    whatItDoes: 'Identifies the scenario across the library, execution history, schedules, and Execution Plans.',
    implications: 'Required before saving a runnable scenario or launching a run. Distinct names prevent ambiguity in comparison reports.',
  },
  'scenario.release': {
    key: 'scenario.release',
    label: 'Release',
    scopeLabel: 'Scenario · Active application',
    whatItDoes: 'Associates the scenario with a release milestone under the active project application.',
    implications: 'Filters comparison views, release scorecards, and Execution Plan tracking without restricting where tests run.',
    defaultValue: 'No release',
  },
  'scenario.start_path': {
    key: 'scenario.start_path',
    label: 'Start mode',
    scopeLabel: 'Scenario builder · Step 1',
    whatItDoes: 'Starts a new scenario from scripts or clones an existing scenario’s scripts, load model, runtime settings, and bindings into a fresh draft.',
    implications: 'Cloning copies settings by value so subsequent edits never modify the source scenario.',
    options: [
      { value: 'new', label: 'New scenario', description: 'Select scripts manually and compose groups from scratch.' },
      { value: 'copy', label: 'Copy existing scenario', description: 'Pre-populate groups, load shape, runtime overrides, and data bindings from a saved scenario.' },
    ],
  },
  'group.clone_search': {
    key: 'group.clone_search',
    label: 'Search saved scenarios',
    scopeLabel: 'Scenario builder · Copy existing',
    whatItDoes: 'Filters saved scenarios in the active project by name, script, data pool, or release before cloning.',
  },
  'group.name': {
    key: 'group.name',
    label: 'Group name',
    scopeLabel: 'Per script group',
    whatItDoes: 'Labels this VUser group in timelines, generator placement rules, transaction SLA overrides, data overrides, and live metrics.',
    implications: 'Every group in a scenario must have a unique name.',
  },
  'group.script': {
    key: 'group.script',
    label: 'Assigned script',
    scopeLabel: 'Per script group',
    whatItDoes: 'Selects the validated runnable script executed by this group’s virtual users.',
    implications: 'Every group requires a script before load validation or launch. Changing a group’s script clears script-specific masked credentials and parameter overrides.',
  },
  'group.vusers': {
    key: 'group.vusers',
    label: 'VUsers',
    scopeLabel: 'Per script group',
    whatItDoes: 'Sets the peak concurrent virtual users executing this group in fixed or simple-ramp load models.',
    bounds: `Load groups: ≥ 1 · Observer canary groups: 1–${OBSERVER_MAX_VUSERS} browser VUsers or 1–${DEVICE_OBSERVER_MAX_VUSERS} devices · A device list sets the count: one VUser per device`,
    defaultValue: '1 VUser',
  },
  'group.role': {
    key: 'group.role',
    label: 'Group role',
    scopeLabel: 'Per script group',
    whatItDoes: 'Controls whether the group drives bulk workload scaling or acts as a bounded diagnostic canary alongside main traffic.',
    implications: `Observer canary groups require a browser or Appium script and clamp concurrency between 1 and ${OBSERVER_MAX_VUSERS} VUsers (browser) or ${DEVICE_OBSERVER_MAX_VUSERS} VUsers (Appium).`,
    defaultValue: 'Load',
    options: [
      { value: 'load', label: 'Load', description: 'Scales with the scenario load curve and generator sizing.' },
      { value: 'observer', label: 'Observer canary', description: `Browser or Appium diagnostic group fixed at 1–${OBSERVER_MAX_VUSERS} browsers or 1–${DEVICE_OBSERVER_MAX_VUSERS} devices (one VUser each) capturing what a person sees alongside bulk load.` },
    ],
  },
  'group.initialization': {
    key: 'group.initialization',
    label: 'Initialization scope',
    scopeLabel: 'Per script group',
    whatItDoes: 'Chooses whether init and teardown actions execute once per virtual user as it ramps up, or once for the whole group.',
    defaultValue: 'Init/teardown per VUser',
    options: [
      { value: 'at_runtime', label: 'Init/teardown per VUser', description: 'Each virtual user runs init before its iterations and teardown when exiting.' },
      { value: 'at_once', label: 'Init/teardown once per group', description: 'Runs group initialization once before traffic begins and teardown after completion. Not for a group of devices: each device signs in for itself.' },
    ],
  },
  'model.family': {
    key: 'model.family',
    label: 'Workload model family',
    scopeLabel: 'Scenario · Step 2',
    whatItDoes: 'Determines how virtual user concurrency or arrival targets vary across time.',
    implications: 'Switching families previews options first; choosing a variant or clicking Apply commits the change.',
    options: [
      { value: 'closed-vuser', label: 'Closed VUsers', description: 'Ramp to a fixed peak VUser count, sustain steady load, and optionally ramp down.' },
      { value: 'stepped-ramp', label: 'Stepped Ramp', description: 'Increase VUsers in equal-duration plateaus to locate saturation thresholds.' },
      { value: 'goal', label: 'Goal-Driven', description: 'Drive target TPS with adaptive concurrency bounded by min/max VUser guardrails.' },
      { value: 'traffic-profile', label: 'Traffic Profile', description: 'Replay time-series telemetry or exact CSV VUser/TPS schedules.' },
    ],
  },
  'model.preset': {
    key: 'model.preset',
    label: 'Load shape variant',
    scopeLabel: 'Scenario · Step 2',
    whatItDoes: 'Selects a concrete load curve variant or starter template inside the chosen workload family.',
    implications: 'Applies the matching phase, stage, or goal structure and unlocks corresponding Step 3 Run settings tabs.',
  },
  'traffic.workload_target': {
    key: 'traffic.workload_target',
    label: 'Workload assignment mode',
    scopeLabel: 'Traffic Profile',
    whatItDoes: 'Selects whether all mapped groups draw series from one shared telemetry/file source or separate uploaded files per group.',
    options: [
      { value: 'shared', label: 'One source for all groups', description: 'Analyze one CSV/XLSX/Prometheus/OpenSearch source and map series to groups.' },
      { value: 'per_group', label: 'Separate file per group', description: 'Upload and align independent CSV/XLSX files per scenario group.' },
    ],
  },
  'traffic.source_kind': {
    key: 'traffic.source_kind',
    label: 'Traffic profile source',
    scopeLabel: 'Traffic Profile',
    whatItDoes: 'Chooses whether load is derived from an uploaded spreadsheet or queried from a configured controller telemetry integration.',
    options: [
      { value: 'file', label: 'CSV / XLSX', description: 'Analyze exported traffic metrics locally on upload.' },
      { value: 'prometheus', label: 'Prometheus', description: 'Query historical PromQL rate/counter series directly from Prometheus.' },
      { value: 'opensearch', label: 'OpenSearch', description: 'Aggregate request timestamps/counts from an OpenSearch index.' },
    ],
  },
  'traffic.mode': {
    key: 'traffic.mode',
    label: 'Schedule runtime target',
    scopeLabel: 'Exact CSV schedule',
    whatItDoes: 'Defines whether the CSV’s numeric columns specify direct VUser counts or Goal-Driven TPS targets.',
    options: [
      { value: 'vuser_driven', label: 'VUser driven', description: 'Follows exact whole-number virtual user schedules at each boundary.' },
      { value: 'goal_oriented', label: 'Goal driven', description: 'Targets throughput (TPS) over time while adapting VUsers using ART and guardrails.' },
    ],
  },
  'traffic.csv_layout': {
    key: 'traffic.csv_layout',
    label: 'CSV table layout',
    scopeLabel: 'Exact CSV schedule',
    whatItDoes: 'Distinguishes wide tables (one target column per group) from long tables (one series identifier column plus one metric column).',
    options: [
      { value: 'wide', label: 'Wide columns', description: 'Select multiple numeric target columns mapped one-to-one onto scenario groups.' },
      { value: 'long', label: 'Long rows', description: 'Identify groups via a series column paired with a single target column.' },
    ],
  },
  'traffic.source_file_or_query': {
    key: 'traffic.source_file_or_query',
    label: 'Source file or query',
    scopeLabel: 'Traffic Profile / CSV',
    whatItDoes: 'Supplies the raw CSV/XLSX dataset, PromQL query, or OpenSearch index query used to extract time-series demand.',
  },
  'traffic.timestamp_column': {
    key: 'traffic.timestamp_column',
    label: 'Timestamp & workbook columns',
    scopeLabel: 'Traffic Profile / CSV',
    whatItDoes: 'Identifies the worksheet, timestamp column, and optional series grouping column from the uploaded file.',
  },
  'traffic.timestamp_mode': {
    key: 'traffic.timestamp_mode',
    label: 'Timestamp format',
    scopeLabel: 'Traffic Profile / CSV',
    whatItDoes: 'Specifies whether timestamps are wall-clock dates/times or relative elapsed offsets (with units such as 0s, 60s, 2m).',
    options: [
      { value: 'absolute', label: 'Absolute date/time', description: 'Parses ISO-8601 or zoned timestamps in the chosen timezone.' },
      { value: 'relative', label: 'Relative elapsed time', description: 'Parses offsets from test start using explicit time units.' },
    ],
  },
  'traffic.timezone': {
    key: 'traffic.timezone',
    label: 'Timezone',
    scopeLabel: 'Traffic Profile / CSV',
    whatItDoes: 'Applies when parsing absolute timestamps that omit an explicit UTC offset.',
    defaultValue: 'UTC',
  },
  'traffic.target_columns': {
    key: 'traffic.target_columns',
    label: 'Workload target columns',
    scopeLabel: 'Traffic Profile / CSV',
    whatItDoes: 'Selects which numeric columns carry the request rate or VUser trajectory to replay, plus optional ART columns.',
  },
  'traffic.series_mapping': {
    key: 'traffic.series_mapping',
    label: 'Group series mapping',
    scopeLabel: 'Traffic Profile / CSV',
    whatItDoes: 'Pairs each scenario group with its analyzed workload series. Groups left unmapped retain their own manual VUser count.',
  },
  'traffic.value_semantics': {
    key: 'traffic.value_semantics',
    label: 'Value semantics, window & scaling',
    scopeLabel: 'Traffic Profile derivation',
    whatItDoes: 'Converts raw source counters or bucket counts into TPS/VUsers, slices a replay window or peak slice, fills gaps, and scales amplitude.',
  },
  'traffic.art_sizing': {
    key: 'traffic.art_sizing',
    label: 'Average response time (ART) sizing',
    scopeLabel: 'TPS Traffic Profile / CSV',
    whatItDoes: 'Estimates VUser capacity from TPS targets via Little’s Law (VUsers ≈ TPS × ART) using a source ART series or an explicit peak ART.',
  },
  'traffic.guardrails': {
    key: 'traffic.guardrails',
    label: 'Adaptive VUser guardrails',
    scopeLabel: 'Goal-oriented Traffic Profile / CSV',
    whatItDoes: 'Caps the adaptive goal controller between Minimum and Maximum VUsers during throughput replay.',
    bounds: 'Max VUsers ≥ Min VUsers ≥ 1',
  },
  'run.runtime_scope': {
    key: 'run.runtime_scope',
    label: 'Runtime scope',
    scopeLabel: 'Step 3 · Runtime settings',
    whatItDoes: 'Switches between Scenario defaults (applied to every group unless overridden) and individual group runtime overrides (effective values over script + scenario defaults).',
    defaultValue: 'Scenario defaults',
    options: [
      { value: 'defaults', label: 'Scenario defaults', description: 'Applies scenario-wide defaults inherited by all script groups unless overridden per group.' },
      { value: 'group', label: 'Group override', description: 'Inspect effective merged values and override settings specifically for the selected group.' },
    ],
  },
  'run.composition_track': {
    key: 'run.composition_track',
    label: 'Composition start offset',
    scopeLabel: 'Per script group',
    whatItDoes: 'Shifts when the selected group starts relative to t = 0 on the scenario timeline.',
    defaultValue: '0s',
  },
  'run.duration': {
    key: 'run.duration',
    label: 'Scenario duration',
    scopeLabel: 'Scenario',
    whatItDoes: 'Sets the active execution window from run start (disabled when iteration-based completion is active).',
    bounds: 'Valid duration string (e.g. 1m, 10m, 1h)',
    defaultValue: '5m / model preset',
  },
  'run.start_delay': {
    key: 'run.start_delay',
    label: 'Start delay',
    scopeLabel: 'Scenario',
    whatItDoes: 'Pauses scenario load start after generator initialization completes so monitoring baselines settle first.',
    defaultValue: 'None (0s)',
  },
  'run.load_group': {
    key: 'run.load_group',
    label: 'Active load group',
    scopeLabel: 'Run phases / Stages / Goal-Driven',
    whatItDoes: 'Selects which scenario group’s offsets, simple ramps, explicit stages, or TPS targets are currently shown for editing.',
  },
  'run.start_offset': {
    key: 'run.start_offset',
    label: 'Start offset',
    scopeLabel: 'Per script group',
    whatItDoes: 'Delays this group’s start relative to the beginning of scenario execution.',
    defaultValue: '0s',
  },
  'run.ramp_up': {
    key: 'run.ramp_up',
    label: 'Ramp-up',
    scopeLabel: 'Group / Closed VUser profile',
    whatItDoes: 'Gradually introduces virtual users from 0 to peak over this duration to avoid cold-start spikes.',
  },
  'run.sustain': {
    key: 'run.sustain',
    label: 'Sustained load',
    scopeLabel: 'Closed VUser profile',
    whatItDoes: 'Holds peak concurrency steady after ramp-up completes. Total scenario duration equals ramp-up + sustain + ramp-down.',
  },
  'run.ramp_down': {
    key: 'run.ramp_down',
    label: 'Ramp-down',
    scopeLabel: 'Group / Closed VUser profile',
    whatItDoes: 'Linearly steps virtual users back down to zero at the end of execution so in-flight requests drain smoothly.',
  },
  'run.ramp_down_enabled': {
    key: 'run.ramp_down_enabled',
    label: 'Ramp down before stopping',
    scopeLabel: 'Closed VUser profile',
    whatItDoes: 'Enables a controlled ramp-down phase after sustained load rather than stopping VUsers immediately.',
    defaultValue: 'Depends on preset',
  },
  'run.profile_scope': {
    key: 'run.profile_scope',
    label: 'Workload profile scope',
    scopeLabel: 'Stepped Ramp / Closed VUser',
    whatItDoes: 'Applies one shared load curve across every group or lets each group configure independent load targets and timings.',
    options: [
      { value: 'scenario', label: 'Each group (same profile)', description: 'Keeps every group synchronized to one shared worksheet configuration.' },
      { value: 'group', label: 'Configure each group', description: 'Unlocks per-group tabs so each script can peak at different VUsers or timings.' },
    ],
  },
  'run.stepped_start_vusers': {
    key: 'run.stepped_start_vusers',
    label: 'Starting load level',
    scopeLabel: 'Stepped Ramp',
    whatItDoes: 'Initial VUser count for Step 1 of the staircase.',
    bounds: '≥ 0 (and < Ending load level)',
  },
  'run.stepped_end_vusers': {
    key: 'run.stepped_end_vusers',
    label: 'Ending load level',
    scopeLabel: 'Stepped Ramp',
    whatItDoes: 'Final VUser level reached on the last step of the staircase.',
    bounds: '≥ 1 (must exceed Starting load level)',
  },
  'run.stepped_increment_by': {
    key: 'run.stepped_increment_by',
    label: 'Step increment mode',
    scopeLabel: 'Stepped Ramp',
    whatItDoes: 'Defines steps either by total step count across the range or by fixed VUsers added per step.',
    options: [
      { value: 'step_count', label: 'Choose number of steps', description: 'Divides the VUser delta across N equal-duration intervals.' },
      { value: 'vusers_per_step', label: 'Choose VUsers per step', description: 'Steps upward by K VUsers per plateau; final step absorbs any remainder.' },
    ],
  },
  'run.stepped_count_or_size': {
    key: 'run.stepped_count_or_size',
    label: 'Step count or VUsers per step',
    scopeLabel: 'Stepped Ramp',
    whatItDoes: 'Controls how many equal-duration steps divide the scenario duration between Starting and Ending load levels.',
    implications: 'Total scenario duration in Run phases must divide cleanly across steps.',
  },
  'run.stage_name': {
    key: 'run.stage_name',
    label: 'Stage name',
    scopeLabel: 'Ramp pattern stage',
    whatItDoes: 'Labels this stage segment in run timelines and stage-level reporting metrics.',
  },
  'run.stage_type': {
    key: 'run.stage_type',
    label: 'Stage type',
    scopeLabel: 'Ramp pattern stage',
    whatItDoes: 'Chooses whether concurrency interpolates linearly upward, holds steady, or ramps downward during this stage.',
    options: [
      { value: 'ramp_up', label: 'Ramp up', description: 'Transitions smoothly upward toward the stage target.' },
      { value: 'hold', label: 'Hold', description: 'Maintains steady VUser or TPS target across the stage.' },
      { value: 'ramp_down', label: 'Ramp down', description: 'Reduces load downward over the stage duration.' },
    ],
  },
  'run.stage_duration': {
    key: 'run.stage_duration',
    label: 'Stage duration',
    scopeLabel: 'Ramp pattern stage',
    whatItDoes: 'Duration of this explicit load stage. All stages together must remain valid within the run timeline.',
  },
  'run.stage_target': {
    key: 'run.stage_target',
    label: 'Stage target (VUsers / TPS)',
    scopeLabel: 'Ramp pattern stage',
    whatItDoes: `Sets the VUser ceiling and/or target TPS rate reached by this stage (Observer groups remain capped at ${OBSERVER_MAX_VUSERS} VUsers, or ${DEVICE_OBSERVER_MAX_VUSERS} for Appium).`,
  },
  'run.goal_target_tps': {
    key: 'run.goal_target_tps',
    label: 'Target TPS',
    scopeLabel: 'Goal-Driven · Per group',
    whatItDoes: 'Requested steady transaction rate for this group; the scenario total is the sum across load groups.',
    bounds: '≥ 0.01 TPS',
  },
  'run.goal_art': {
    key: 'run.goal_art',
    label: 'Average response time (ART)',
    scopeLabel: 'Goal-Driven · Per group',
    whatItDoes: 'Expected round-trip latency paired with Target TPS (Concurrency ≈ TPS × ART) to compute seed VUser headroom and validate capacity.',
    implications: 'Required on every group before running Goal-Driven capacity checks or saving a complete scenario.',
  },
  'run.goal_guardrails': {
    key: 'run.goal_guardrails',
    label: 'Goal-Driven guardrails',
    scopeLabel: 'Goal-Driven',
    whatItDoes: 'Bounds adaptive concurrency (Min/Max VUsers), latency/error ceilings, and breach-stop behavior while chasing target TPS.',
    implications: 'Stop on sustained guardrail breach aborts the run if error rate or P95 stays breached across the breach window.',
  },
  'run.goal_ceilings': {
    key: 'run.goal_ceilings',
    label: 'Goal limits & protocol ceilings',
    scopeLabel: 'Goal-Driven / Traffic Profile',
    whatItDoes: 'Sets latency, HTTP/protocol error limits, or LLM token/TTFT ceilings evaluated by the goal controller.',
  },
  'run.early_stop': {
    key: 'run.early_stop',
    label: 'Protect the run (Early stop)',
    scopeLabel: 'Advanced settings · Scenario',
    whatItDoes: 'Automatically aborts execution in any load model if overall failed actions exceed the error threshold continuously over the sustained window.',
    implications: 'Runs independently alongside Goal-Driven max-error guardrails; partial interval evidence is preserved.',
  },
  'run.script_shakeout': {
    key: 'run.script_shakeout',
    label: 'Script shakeout gate',
    scopeLabel: 'Advanced settings · Scenario',
    whatItDoes: 'Executes each group once before full load begins and pauses for review with failure evidence if any action fails.',
    defaultValue: 'Disabled',
  },
  'run.resource_baseline': {
    key: 'run.resource_baseline',
    label: 'Resource baseline windows',
    scopeLabel: 'Advanced settings · Scenario',
    whatItDoes: 'Captures 5-minute pre-run and post-run baseline telemetry from bound monitors around the test window.',
    defaultValue: 'Disabled',
  },
  'run.assurance_flag': {
    key: 'run.assurance_flag',
    label: 'Error-handling assurance override',
    scopeLabel: 'Advanced settings · Scenario default',
    whatItDoes: 'Toggles scenario-wide Continue on error or Fail transaction on error message policies directly from Advanced settings.',
  },
  'run.telemetry_policy': {
    key: 'run.telemetry_policy',
    label: 'Telemetry policies',
    scopeLabel: 'Advanced settings · Scenario',
    whatItDoes: 'Binds project Telemetry Acceptance and Budget policies evaluated automatically against every run of this scenario.',
    defaultValue: 'None',
  },
  'run.joint_evidence': {
    key: 'run.joint_evidence',
    label: 'Joint evidence projection',
    scopeLabel: 'Advanced settings · Scenario',
    whatItDoes: 'Records exact joint sample counts across up to 3 combined dimensions (plus at most one promoted property category) instead of separate marginal totals.',
    defaultValue: 'Off',
  },
  'run.transaction_sla_default': {
    key: 'run.transaction_sla_default',
    label: 'Default transaction response-time SLA',
    scopeLabel: 'Advanced settings · All groups',
    whatItDoes: 'Requires at least 95% of successful named business transactions to finish within this threshold (in seconds). Request/action rows and failed samples are excluded.',
    bounds: '> 0 seconds (leave blank to require SLAs only on overridden groups)',
  },
  'run.transaction_sla_group': {
    key: 'run.transaction_sla_group',
    label: 'Group transaction SLA override',
    scopeLabel: 'Advanced settings · Per group',
    whatItDoes: 'Overrides the default transaction SLA threshold specifically for one script group, or inherits the scenario default.',
  },
  'placement.sharing_mode': {
    key: 'placement.sharing_mode',
    label: 'Generator sharing',
    scopeLabel: 'Scenario placement default',
    whatItDoes: 'Chooses whether load generators may run multiple tests concurrently or reserve exclusive dedicated generators.',
    defaultValue: 'Shared capacity',
    options: [
      { value: 'shared', label: 'Shared capacity', description: 'Permits concurrent test scheduling up to generator capacity budgets.' },
      { value: 'dedicated', label: 'Dedicated generators', description: 'Reserves generators exclusively for this test when capacity permits.' },
    ],
  },
  'placement.mode': {
    key: 'placement.mode',
    label: 'Generator placement mode',
    scopeLabel: 'Scenario / Group placement',
    whatItDoes: 'Controls how controller scheduling selects worker pods/hosts for VUser execution.',
    options: [
      { value: 'inherit', label: 'Inherit scenario default', description: 'Follows the scenario-level placement strategy and continuity settings.' },
      { value: 'auto', label: 'Automatic placement', description: 'Distributes VUsers automatically across compatible healthy generators.' },
      { value: 'specific_hosts', label: 'Pin to host(s)', description: 'Restricts execution to the checked generator host targets.' },
      { value: 'region_weighted', label: 'Region-weighted placement', description: 'Splits VUser distribution proportionally across named cloud regions.' },
      { value: 'load_zone_weighted', label: 'Load-zone-weighted placement', description: 'Balances traffic using positive integer weights across availability zones.' },
      { value: 'required_labels', label: 'Require capability', description: 'Constrains scheduling to generators advertising every required capability value.' },
    ],
  },
  'placement.pinned_hosts': {
    key: 'placement.pinned_hosts',
    label: 'Pinned generator hosts',
    scopeLabel: 'Specific hosts placement',
    whatItDoes: 'Selects explicit load generators to run this workload. Selecting multiple hosts shards capacity proportionally.',
  },
  'placement.weights': {
    key: 'placement.weights',
    label: 'Region / zone weights',
    scopeLabel: 'Weighted placement',
    whatItDoes: 'Assigns positive whole-number weights governing proportional VUser distribution across regions or zones.',
    bounds: 'Positive whole numbers (≥ 1)',
  },
  'placement.required_labels': {
    key: 'placement.required_labels',
    label: 'Required generator capabilities',
    scopeLabel: 'Capability-constrained placement',
    whatItDoes: 'Requires matched label key=value attributes (e.g. hardware tier, VPC, network egress) on every eligible generator.',
  },
  'placement.tolerate_generator_loss': {
    key: 'placement.tolerate_generator_loss',
    label: 'Tolerate generator loss',
    scopeLabel: 'Scenario placement default',
    whatItDoes: 'Keeps the run alive on surviving generators if a worker node fails, optionally drawing from spare capacity.',
  },
  'placement.recovery_spare_vusers': {
    key: 'placement.recovery_spare_vusers',
    label: 'Recovery spare VUser budget',
    scopeLabel: 'Scenario placement default',
    whatItDoes: 'Reserves idle standby VUsers on other Kubernetes workers (for stateless HTTP workloads) to replace a lost generator without exceeding quotas.',
    bounds: '0 (disabled) – 1,000,000 VUsers',
    defaultValue: '0',
  },
  'placement.failover_continuity': {
    key: 'placement.failover_continuity',
    label: 'Continue through controller failover',
    scopeLabel: 'Scenario placement default',
    whatItDoes: 'Allows a standby HA controller replica to adopt active test runs if the leading controller process fails.',
  },
  'data.pool_source': {
    key: 'data.pool_source',
    label: 'Data pool',
    scopeLabel: 'Run or plan entry binding',
    whatItDoes: 'Selects the project data pool a run or plan entry binding reads.',
  },
  'data.alias': {
    key: 'data.alias',
    label: 'Binding alias',
    scopeLabel: 'Run or plan entry binding',
    whatItDoes: 'Maps this dataset to template references like {{data.<alias>.<column>}} across every script group in the scenario.',
    implications: 'Aliases must match what scripts reference and be unique within the scenario.',
  },
  'data.selection_strategy': {
    key: 'data.selection_strategy',
    label: 'Row selection / iteration strategy',
    scopeLabel: 'Run or plan entry binding',
    whatItDoes: 'Controls whether VUsers read rows sequentially, randomly, uniquely, or consume/lease live table rows dynamically.',
  },
  'data.table_lifetime': {
    key: 'data.table_lifetime',
    label: 'Table lifetime',
    scopeLabel: 'Run or plan entry binding',
    whatItDoes: 'Selects between an immutable run-start Snapshot, an ephemeral Run-scoped live queue, or a persistent Project live table.',
    options: [
      { value: 'snapshot', label: 'Snapshot (isolated rows)', description: 'Copies rows at launch into a read-only run snapshot.' },
      { value: 'run', label: 'Run (shared queue)', description: 'Shares mutable rows or work items across VUsers for one run only.' },
      { value: 'project', label: 'Project (persistent live table)', description: 'Attaches a persistent shared project table surviving across runs.' },
    ],
  },
  'data.live_seed_policy': {
    key: 'data.live_seed_policy',
    label: 'Live table options & durability',
    scopeLabel: 'Run / Project live table',
    whatItDoes: 'Configures work-queue vs shared-column behavior, initial seeding, empty-table waits, end-of-run persistence, recovery durability, and size limits.',
  },
  'run.parameter_overrides': {
    key: 'run.parameter_overrides',
    label: 'Parameter overrides',
    scopeLabel: 'Per script group',
    whatItDoes: "Shows each group's effective parameter values and overrides them for this scenario.",
  },
  'run.monitor_bindings': {
    key: 'run.monitor_bindings',
    label: 'Monitor source bindings',
    scopeLabel: 'Saved scenario · Run settings',
    whatItDoes: 'Attaches telemetry monitor sources directly to the saved scenario so launches capture infrastructure metrics alongside load.',
  },
  'run.metric_slas': {
    key: 'run.metric_slas',
    label: 'Metric SLAs',
    scopeLabel: 'Scenario · Run settings',
    whatItDoes: 'Pass/fail limits on route latency and monitored metrics, judged when the run ends and shown in the run report. The scenario inherits the system defaults and can override or turn off each one, and add limits of its own.',
    implications: 'Metric SLAs never alert or stop a run. A fail-severity SLA that the run reports but cannot judge makes the result inconclusive.',
  },
  'run.monitor_rules': {
    key: 'run.monitor_rules',
    label: 'Provider-pinned metric SLAs',
    scopeLabel: 'Scenario · Run settings',
    whatItDoes: 'Metric SLAs pinned to one monitor source and judged with that provider\'s own rules (an exact series, an exact terminal window or a total) on settled monitor buckets from Prometheus, Elastic, or Dynatrace. They are judged after collection and never stop load execution early.',
  },
  'review.scenario_name': {
    key: 'review.scenario_name',
    label: 'Scenario name (Review)',
    scopeLabel: 'Step 5 · Review',
    whatItDoes: 'Confirms or updates the saved scenario name before final capacity validation and saving.',
  },
  'review.release': {
    key: 'review.release',
    label: 'Release (Review)',
    scopeLabel: 'Step 5 · Review',
    whatItDoes: 'Assigns or creates an application release before saving or launching a test from this scenario.',
  },
  'review.validate_load_model': {
    key: 'review.validate_load_model',
    label: 'Validate load model',
    scopeLabel: 'Step 5 · Review',
    whatItDoes: 'Checks modeled VUser demand, generator capacity, protocol density, data bindings, and placement constraints against controller inventory.',
    implications: 'Optional before saving unless you want capacity verification first; recommended before scheduling automated launches.',
  },
}

function normalizeLabelText(raw: string): string {
  return raw.replace(/\*/g, '').replace(/\s+/g, ' ').trim().toLowerCase()
}

function inferFieldKeyFromControlLabel(control: Element): string | null {
  const aria = control.getAttribute('aria-label')
  const labeledByText = control.closest('label')?.querySelector('span, legend')?.textContent || control.closest('label')?.textContent
  const label = normalizeLabelText(aria || labeledByText || '')
  if (!label) return null
  if (label === 'duration' || label.startsWith('duration ') || label === 'duration unit') return 'run.duration'
  if (label === 'start delay' || label.startsWith('start delay ')) return 'run.start_delay'
  if (label === 'start offset' || label.startsWith('start offset ')) return 'run.start_offset'
  if (label === 'ramp up' || label === 'ramp-up' || label.startsWith('ramp up ') || label.startsWith('ramp-up ')) return 'run.ramp_up'
  if (label === 'sustained load' || label.startsWith('sustained load ')) return 'run.sustain'
  if (label === 'ramp down' || label === 'ramp-down' || label.startsWith('ramp down ') || label.startsWith('ramp-down ')) return 'run.ramp_down'
  if (label.includes('breach window') && !label.includes('protect the run')) return 'run.goal_guardrails'
  if (label.includes('protect the run sustained')) return 'run.early_stop'
  if (label.includes('timezone')) return 'traffic.timezone'
  if (label === 'release' || label === 'new release name') return 'scenario.release'
  return null
}

/**
 * Resolves the focused or clicked element inside Scenario Builder to either:
 * - Layer A: `{ key: 'runtime-config:<path>' }` from `[data-override-path]` / `[data-catalog-path]`
 * - Layer B: `{ key: '<scenario-field>', rowIndex? }` from `[data-scenario-field]` (or label fallback)
 */
export function resolveScenarioFieldFromEventTarget(target: EventTarget | null): SelectedSettingTarget | null {
  if (!(target instanceof Element)) return null

  const runtimeEl = target.closest<HTMLElement>('[data-override-path], [data-catalog-path]')
  const scenarioEl = target.closest<HTMLElement>('[data-scenario-field]')

  const buttonAncestor = target.closest('button')
  const summaryAncestor = target.closest('summary')
  const isRadioButton = buttonAncestor?.getAttribute('role') === 'radio'
  const isPressedToggleInField = Boolean(scenarioEl && buttonAncestor?.hasAttribute('aria-pressed'))
  const buttonHasExplicitField = Boolean(
    buttonAncestor
    && (
      buttonAncestor.hasAttribute('data-scenario-field')
      || buttonAncestor.hasAttribute('data-override-path')
      || buttonAncestor.hasAttribute('data-catalog-path')
      || isRadioButton
      || isPressedToggleInField
    ),
  )
  // Ignore generic action/nav/tab buttons and <details><summary> toggles unless
  // the button itself carries explicit field/radio semantics.
  if (summaryAncestor) return null
  if (buttonAncestor && !buttonHasExplicitField) return null
  if (buttonAncestor?.getAttribute('role') === 'tab' && !buttonAncestor.hasAttribute('data-scenario-field')) return null

  // If both a [data-scenario-field] and a runtime catalog attribute exist, pick
  // whichever is the closer ancestor (e.g. a group field wrapping a catalog widget).
  let preferScenario = false
  if (scenarioEl && runtimeEl) {
    preferScenario = !scenarioEl.contains(runtimeEl) || runtimeEl === scenarioEl
  } else if (scenarioEl) {
    preferScenario = true
  }

  if (preferScenario && scenarioEl) {
    const key = scenarioEl.dataset.scenarioField
    if (!key) return null
    const rowEl = target.closest<HTMLElement>('[data-scenario-row-index]')
    const rawRow = rowEl?.dataset.scenarioRowIndex
    const rowIndex = rawRow !== undefined && rawRow !== '' && Number.isFinite(Number(rawRow))
      ? Number(rawRow)
      : undefined
    return rowIndex !== undefined ? { key, rowIndex } : { key }
  }

  if (runtimeEl) {
    const resolvedEl = runtimeEl.classList.contains('runtime-override-kv-row')
      ? (runtimeEl.parentElement?.closest<HTMLElement>('[data-override-path], [data-catalog-path]') ?? runtimeEl)
      : runtimeEl
    const rawPath = resolvedEl.dataset.overridePath || resolvedEl.dataset.catalogPath || ''
    const path = rawPath.replace(/^config\./, '')
    if (!path) return null
    return { key: `${RUNTIME_CONFIG_SELECTION_PREFIX}${path}` }
  }

  const interactive = target.closest('input, select, textarea, [role="radio"], [role="slider"]')
  if (interactive) {
    const inferred = inferFieldKeyFromControlLabel(interactive)
    if (inferred) return { key: inferred }
  }

  return null
}
