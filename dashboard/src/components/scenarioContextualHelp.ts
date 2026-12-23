import { readStoredString, writeStoredString } from '../utils/browserStorage'
import type { CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import { DEVICE_OBSERVER_MAX_VUSERS, OBSERVER_MAX_VUSERS } from './observerGroupModel'
import type { ScenarioSourceMode, ScenarioWizardStep } from './scenarioWizardUtils'
export {
  parseSelectedScenarioField,
  resolveScenarioFieldFromEventTarget,
  RUNTIME_CONFIG_EXTRA_NOTES,
  RUNTIME_CONFIG_SELECTION_PREFIX,
  RUNTIME_UNCATALOGED_FIELD_HELP,
  SCENARIO_FIELD_HELP,
  type ParsedSelectedScenarioField,
  type ScenarioFieldHelpEntry,
  type ScenarioFieldHelpOption,
} from './scenarioFieldHelpCatalog'

export type ScenarioRightRailTab = 'preview' | 'help' | 'configured'
export type ScenarioRunHelpSection = 'composition' | 'stages' | 'phases' | 'advanced' | 'runtime' | 'parameters' | 'monitoring' | 'infrastructure'
export type RuntimeViewHelpId = 'summary' | CanonicalRuntimeGroupId
export type ScenarioRuntimeHelpScope = 'defaults' | 'group'

export const SCENARIO_BUILDER_RAIL_OPEN_KEY = 'apexload.scenarioBuilder.railOpen'
export const SCENARIO_BUILDER_RAIL_TAB_KEY = 'apexload.scenarioBuilder.railTab'

export function readStoredScenarioRightRailOpen(): boolean {
  return readStoredString(SCENARIO_BUILDER_RAIL_OPEN_KEY) !== 'false'
}

export function writeStoredScenarioRightRailOpen(open: boolean): void {
  writeStoredString(SCENARIO_BUILDER_RAIL_OPEN_KEY, open ? 'true' : 'false')
}

export function readExplicitScenarioRightRailTab(): ScenarioRightRailTab | null {
  const stored = readStoredString(SCENARIO_BUILDER_RAIL_TAB_KEY)
  if (stored === 'preview' || stored === 'help' || stored === 'configured') return stored
  return null
}

export function readStoredScenarioRightRailTab(): ScenarioRightRailTab {
  return readExplicitScenarioRightRailTab() ?? 'preview'
}

export function defaultScenarioRightRailTab(
  step: ScenarioWizardStep,
  runSection: ScenarioRunHelpSection | undefined,
  showModelPreview: boolean,
): ScenarioRightRailTab {
  if (
    step === 'scripts'
    || step === 'data'
    || (step === 'run' && (runSection === 'runtime' || runSection === 'parameters' || runSection === 'monitoring' || runSection === 'infrastructure'))
  ) {
    return 'help'
  }
  return showModelPreview ? 'preview' : 'help'
}

export function writeStoredScenarioRightRailTab(tab: ScenarioRightRailTab): void {
  writeStoredString(SCENARIO_BUILDER_RAIL_TAB_KEY, tab)
}

export interface ScenarioHelpTopic {
  eyebrow: string
  title: string
  summary: string
  points: readonly string[]
  docsHash: string
  docsLabel: string
}

export interface ConfiguredScenarioItem {
  id: string
  label: string
  value: string
  status: 'configured' | 'attention' | 'default'
  step: ScenarioWizardStep
  runSection?: ScenarioRunHelpSection
  jumpLabel: string
}

const SCENARIO_GUIDE_HASH = '#/docs?guide=user-guide&article=scenarios&section=building-a-scenario'
const LIVE_TABLES_GUIDE_HASH = '#/docs?guide=user-guide&article=project-live-tables'
const EXECUTION_GUIDE_HASH = '#/docs?guide=user-guide&article=execution&section=launching-a-test'

function getRuntimeSubtabHelp(
  runtimeView: RuntimeViewHelpId = 'summary',
  runtimeScope: ScenarioRuntimeHelpScope = 'defaults',
): ScenarioHelpTopic {
  const scopeNote = runtimeScope === 'defaults'
    ? 'Scope: Scenario defaults apply to every script group unless that group explicitly overrides the field.'
    : 'Scope: Group override merges engine/script defaults and Scenario defaults below this group’s explicit overrides.'

  switch (runtimeView) {
    case 'target_identity':
      return {
        eyebrow: 'Runtime settings · 1. Target & identity',
        title: 'Target endpoints, identity & environment',
        summary: 'Override base URLs, SOAP endpoints, database drivers/DSNs, messaging targets, and key-level environment variables without duplicating full scripts.',
        points: [
          'Environment variables merge key-by-key over script definitions; removing an overridden key restores inheritance without wiping sibling keys.',
          scopeNote,
          'Passwords and tokens must use {{secret.NAME}} references rather than inline literals.',
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
    case 'run_logic_pacing':
      return {
        eyebrow: 'Runtime settings · 2. Run logic & pacing',
        title: 'Iterations, workload model, TPS pacing & LLM gates',
        summary: 'Tune closed vs open workload execution, inter-iteration pacing, arrival rate parameters, and concurrency gates for LLM requests.',
        points: [
          'TPS pacing controls the group iteration rate (not raw HTTP requests/sec); arrival process, burstiness, seed, and rate stages apply only when Workload model is open.',
          'Max concurrent VUsers applies in every pacing mode, strictly gating llm_request actions and LLM-tagged HTTP requests.',
          'Block scheduling, action sequence, and run logic blocks appear read-only below the editable grid; non-sequential scheduling or a non-empty sequence turns off Java shared-JVM pooling.',
          scopeNote,
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
    case 'think_time':
      return {
        eyebrow: 'Runtime settings · 3. Think time',
        title: 'Pause distribution, bounds & multipliers',
        summary: 'Scale, cap, or bypass scripted pauses between steps without rewriting the underlying script.',
        points: [
          'Exponential think time caps raw random draws at 4 × Maximum wait before applying the multiplier and hard Limit cap.',
          'Ignore think time bypasses scripted think-time sleeps across all actions while pacing delays still run.',
          scopeNote,
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
    case 'security_proxy_auth':
      return {
        eyebrow: 'Runtime settings · 5. Security, proxy & auth',
        title: 'TLS verification, proxies, credentials & WS-Security',
        summary: 'Configure TLS bounds, proxy routing, host-scoped authentication, Playwright script review policies, and SOAP WS-Security headers.',
        points: [
          'Skipping TLS certificate verification accepts any server certificate (including untrusted hosts); use only against isolated test environments.',
          'SOAP WS-Security Timestamp sends wsu:Timestamp with a 300 s default TTL when enabled; choose Not sent to suppress it even if the script sets one.',
          scopeNote,
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
    case 'protocol_behavior_session':
      return {
        eyebrow: 'Runtime settings · 6. Protocol behavior & session',
        title: 'Session cache, cookies, HTTP behavior & SOAP envelopes',
        summary: 'Manage per-iteration cookie/cache clearing, excluded MIME rules, HTTP error/Aura policies, SOAP namespaces, and browser capabilities.',
        points: [
          'Simulate a new user each iteration clears both learned cookies and simulated cache before each iteration; cache and HTML discovery MIME exclusions list one exact MIME type per line.',
          'SOAP namespace overrides merge prefixes per key over scripts unless replaced whole; script-level HTTP header cleanup rules remain authored in the Script Editor.',
          scopeNote,
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
    case 'transport_connections':
      return {
        eyebrow: 'Runtime settings · 4. Transport & connections',
        title: 'HTTP/QUIC negotiation, DNS, timeouts & JVM runtime',
        summary: 'Configure HTTP protocol negotiation, HTTP/3 QUIC timers, IP family, per-VUser DNS cache, network timeouts, and Java VUser JVM/classpath settings.',
        points: [
          'Inherit follows lower layers; auto auto-negotiates HTTP/1.1 or HTTP/2; required HTTP/2 never falls back to HTTP/1.1. Connection-specific headers require HTTP/1.1.',
          'Timeouts require ≥ 1 ms (clear or enter 0 to inherit). Per-VUser DNS cache entries expire after 60 s independently of OS caches.',
          'Java VUsers: shared JVMs pack thousands of VUsers per pod (requires Java 17/21, jar-only classpaths, sequential blocks, no native code); LoadRunner threads require operator enablement and script re-approval.',
          scopeNote,
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
    case 'errors_logging_diagnostics':
      return {
        eyebrow: 'Runtime settings · 7. Errors, logging & diagnostics',
        title: 'Error recovery, retries, log detail, redaction & analytics',
        summary: 'Control failure tolerance, retry filtering, log verbosity, capture budgets, RE2 redaction patterns, and property analytics promotion.',
        points: [
          'Retryable failure conditions: ticking nothing means no filter (every failed step including 4xx and assertions is retried up to Max retries; set Max retries to 0 to stop retries).',
          'Log level Standard vs Extended increases retained diagnostics (parameter values, response bodies, trace headers); RE2 redaction rules scrub retained evidence.',
          'Response property analytics promotes up to 4 non-sensitive categories (16 values each; unapproved aggregate to “other”, missing to “missing”).',
          scopeNote,
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
    case 'summary':
    default:
      return {
        eyebrow: 'Step 3 · Runtime settings',
        title: 'Runtime settings overview & inheritance',
        summary: 'Inspect effective runtime configuration and pick any canonical category pill (1–7) above or click Search settings to jump directly to a field.',
        points: [
          scopeNote,
          'Only fields you explicitly change are saved as overrides; clicking Reset to inherited clears an override cleanly.',
          'Click or focus any setting field inside tabs 1–7 to inspect its engine default, bounds, and current value right here.',
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
  }
}

export function getScenarioStepHelp(
  step: ScenarioWizardStep,
  options?: {
    runSection?: ScenarioRunHelpSection
    runtimeView?: RuntimeViewHelpId
    runtimeScope?: ScenarioRuntimeHelpScope
    sourceMode?: ScenarioSourceMode
    isGoalDriven?: boolean
  },
): ScenarioHelpTopic {
  const runSection = options?.runSection
  const sourceMode = options?.sourceMode ?? 'shape'
  const isGoalDriven = Boolean(options?.isGoalDriven)

  switch (step) {
    case 'scripts':
      return {
        eyebrow: 'Step 1 · Scripts & groups',
        title: 'Choose scripts and group roles',
        summary: 'Each group binds one runnable script, its VUser role, and how virtual users initialize.',
        points: [
          `Load groups drive the planned traffic curve; observer groups run 1–${OBSERVER_MAX_VUSERS} real browsers or 1–${DEVICE_OBSERVER_MAX_VUSERS} real devices as canary/diagnostic VUsers.`,
          'At runtime waits until each VUser starts before running init; At once starts init together when the group begins.',
          'Assigning an application and release files the scenario without locking where it can run later.',
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
    case 'source':
      if (sourceMode === 'traffic_profile' || sourceMode === 'csv_driven') {
        return {
          eyebrow: 'Step 2 · Traffic source',
          title: sourceMode === 'csv_driven' ? 'Map an exact CSV schedule' : 'Shape load from production traffic',
          summary: sourceMode === 'csv_driven'
            ? 'Upload wide or long CSV columns directly to VUser or TPS schedules without resampling.'
            : 'Analyze production telemetry or CSV series, map columns to groups, and apply a derived runtime profile.',
          points: [
            'Browsing model cards does not overwrite your active model until you pick a variant or click Apply.',
            'RPS/TPS series require per-group Average response time (ART) estimates so Little’s Law can size VUsers.',
          ],
          docsHash: SCENARIO_GUIDE_HASH,
          docsLabel: 'Read Building a Scenario',
        }
      }
      if (sourceMode === 'existing') {
        return {
          eyebrow: 'Step 2 · Copy existing',
          title: 'Copy scripts and load model',
          summary: 'Copies the source scenario’s script groups, load stages, runtime overrides, and parameter overrides without changing the original.',
          points: [
            'Give the copied draft a distinct Scenario name so results and lists stay easy to tell apart.',
          ],
          docsHash: SCENARIO_GUIDE_HASH,
          docsLabel: 'Read Building a Scenario',
        }
      }
      return {
        eyebrow: 'Step 2 · Model & shape',
        title: isGoalDriven ? 'Goal-driven throughput model' : 'Pick a workload family and variant',
        summary: isGoalDriven
          ? 'Goal-driven scenarios vary VUsers adaptively within guardrails to maintain target TPS.'
          : 'Choose how load evolves over time (Fixed VUsers, Stepped Ramp, Goal-Driven, or Traffic Profile).',
        points: [
          'Switching cards previews each family; clicking Use <Preset> or Apply commits the shape.',
          'Each model unlocks matching tabs under Run settings.',
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
    case 'run':
      if (runSection === 'advanced') {
        return {
          eyebrow: 'Step 3 · Advanced settings',
          title: 'Run protection, guardrails, and SLAs',
          summary: 'Configure early stop error protection, joint evidence dimensions, transaction response-time thresholds, and metric SLAs.',
          points: [
            'Protect the run halts any load model if error rates remain above your threshold for the sustained window.',
            'Transaction response-time SLAs inherit scenario defaults unless overridden per group.',
            'Metric SLAs set pass/fail limits on route latency and monitored metrics. They are judged when the run ends and never alert or stop a run; each system default can be kept, overridden or turned off.',
          ],
          docsHash: EXECUTION_GUIDE_HASH,
          docsLabel: 'Read Launching a Test',
        }
      }
      if (runSection === 'runtime') {
        return getRuntimeSubtabHelp(options?.runtimeView, options?.runtimeScope)
      }
      if (runSection === 'parameters') {
        return {
          eyebrow: 'Step 3 · Parameters',
          title: 'Per-group parameter overrides',
          summary: "Adjust a script group's parameter values and selection policy for this scenario's runs.",
          points: [
            'The builder changes how a parameter reads its data, not which dataset or column it reads; change that in the script editor. An older override that repoints one shows locked; Reset clears it.',
            'Execution plan entries and individual runs can still override these values.',
          ],
          docsHash: SCENARIO_GUIDE_HASH,
          docsLabel: 'Read Building a Scenario',
        }
      }
      if (runSection === 'monitoring') {
        return {
          eyebrow: 'Step 3 · Monitoring',
          title: 'Monitor sources for this scenario',
          summary: 'Bind monitor sources to a saved scenario so its runs collect infrastructure metrics alongside load.',
          points: [
            'Monitor bindings save separately from the scenario: save them here before leaving the builder.',
            'Pass/fail limits on what these monitors report are metric SLAs, under Advanced settings. Required monitoring that stays incomplete makes the result inconclusive.',
          ],
          docsHash: EXECUTION_GUIDE_HASH,
          docsLabel: 'Read Launching a Test',
        }
      }
      if (runSection === 'infrastructure') {
        return {
          eyebrow: 'Step 3 · Placement',
          title: 'Controller continuity and generator placement',
          summary: 'Choose automatic generator assignment, affinity labels, region weights, or spare VUser recovery capacity.',
          points: [
            'Recovery spare VUser budget > 0 reserves idle worker headroom against project/pool quotas.',
            'Group placement inherits the scenario default unless overridden for specific workloads.',
          ],
          docsHash: EXECUTION_GUIDE_HASH,
          docsLabel: 'Read Launching a Test',
        }
      }
      return {
        eyebrow: 'Step 3 · Run settings',
        title: isGoalDriven ? 'Throughput targets & ART sizing' : 'Tune composition, ramps, and phases',
        summary: isGoalDriven
          ? 'Concurrency follows Little’s Law (VUsers ≈ TPS × ART), bounded by your min/max VUser guardrails.'
          : 'Adjust per-group VUsers, start offsets, ramps, or equal steps across the scenario duration.',
        points: [
          'Use the composition timeline handles or numeric inputs to stagger group starts and ramp durations.',
          'Observer groups keep small fixed counts beside high-scale load groups.',
        ],
        docsHash: SCENARIO_GUIDE_HASH,
        docsLabel: 'Read Building a Scenario',
      }
    case 'data':
      return {
        eyebrow: 'Step 4 · Data',
        title: 'Review the data your scripts read',
        summary: 'Each dataset shows where it comes from, who reads it and its rows.',
        points: [
          'Data is set up in each script: Edit in script editor changes a dataset or link, and Edit in Test data changes a data pool or project live table.',
          'An execution plan entry or a run can still replace a data name for its own runs.',
          'Parameter overrides are under Run settings › Parameters, and monitoring under Run settings › Monitoring.',
        ],
        docsHash: LIVE_TABLES_GUIDE_HASH,
        docsLabel: 'Read Project Live Tables',
      }
    case 'review':
      return {
        eyebrow: 'Step 5 · Review',
        title: 'Verify configuration, validate, and save',
        summary: 'Review the scenario name, release, group totals, and test data before saving or launching a run.',
        points: [
          'Brand-new incomplete drafts save as project drafts via Save draft / Save scenario; while editing a saved scenario, Save scenario updates it once complete and Save as new draft stores unfinished work separately.',
          'Validate load model checks current generator feasibility and capacity; it is optional before saving unless you want pre-run capacity verification.',
        ],
        docsHash: EXECUTION_GUIDE_HASH,
        docsLabel: 'Read Launching a Test',
      }
  }
}
