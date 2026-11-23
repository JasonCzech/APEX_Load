import { readStoredString, writeStoredString } from '../utils/browserStorage'
import type { ScenarioSourceMode, ScenarioWizardStep } from './scenarioWizardUtils'

export type ScenarioRightRailTab = 'preview' | 'help' | 'configured'
export type ScenarioRunHelpSection = 'composition' | 'stages' | 'phases' | 'advanced' | 'runtime' | 'infrastructure'

export const SCENARIO_BUILDER_RAIL_OPEN_KEY = 'apexload.scenarioBuilder.railOpen'
export const SCENARIO_BUILDER_RAIL_TAB_KEY = 'apexload.scenarioBuilder.railTab'

export function readStoredScenarioRightRailOpen(): boolean {
  return readStoredString(SCENARIO_BUILDER_RAIL_OPEN_KEY) !== 'false'
}

export function writeStoredScenarioRightRailOpen(open: boolean): void {
  writeStoredString(SCENARIO_BUILDER_RAIL_OPEN_KEY, open ? 'true' : 'false')
}

export function readStoredScenarioRightRailTab(): ScenarioRightRailTab {
  const stored = readStoredString(SCENARIO_BUILDER_RAIL_TAB_KEY)
  if (stored === 'preview' || stored === 'help' || stored === 'configured') return stored
  return 'preview'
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

export function getScenarioStepHelp(
  step: ScenarioWizardStep,
  options?: {
    runSection?: ScenarioRunHelpSection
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
          'Load groups drive the planned traffic curve; observer groups run 1-5 canary/diagnostic VUsers.',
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
          summary: 'Copies the source scenario’s script groups, load stages, runtime overrides, and data bindings without changing the original.',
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
          summary: 'Configure early stop error protection, joint evidence dimensions, and transaction response-time thresholds.',
          points: [
            'Protect the run halts any load model if error rates remain above your threshold for the sustained window.',
            'Transaction response-time SLAs inherit scenario defaults unless overridden per group.',
          ],
          docsHash: EXECUTION_GUIDE_HASH,
          docsLabel: 'Read Launching a Test',
        }
      }
      if (runSection === 'runtime') {
        return {
          eyebrow: 'Step 3 · Runtime settings',
          title: 'Scenario and group runtime overrides',
          summary: 'Layer scenario-wide or group-specific timeouts, think times, HTTP transport, or logging over each script.',
          points: [
            'Only fields you explicitly change are saved as overrides; untouched fields inherit script defaults.',
            'Passwords and tokens must use {{secret.NAME}} references rather than inline literals.',
          ],
          docsHash: SCENARIO_GUIDE_HASH,
          docsLabel: 'Read Building a Scenario',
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
        title: 'Bind pools, live tables, and monitor rules',
        summary: 'Attach parameterized datasets and project live tables required by your script aliases.',
        points: [
          'Snapshot copies a read-only slice per run; Run creates an ephemeral producer/consumer queue; Project connects a persistent shared live table.',
          'Saved scenarios can also bind monitoring readiness rules so degraded telemetry gates launch or flags results.',
        ],
        docsHash: LIVE_TABLES_GUIDE_HASH,
        docsLabel: 'Read Project Live Tables',
      }
    case 'review':
      return {
        eyebrow: 'Step 5 · Review',
        title: 'Verify configuration, validate, and save',
        summary: 'Review the scenario name, release, group totals, and data bindings before saving or launching a run.',
        points: [
          'Save scenario saves incomplete work as a project draft unless all required fields are ready.',
          'Validate load model checks current generator feasibility and capacity; it is optional before saving unless you want pre-run capacity verification.',
        ],
        docsHash: EXECUTION_GUIDE_HASH,
        docsLabel: 'Read Launching a Test',
      }
  }
}
