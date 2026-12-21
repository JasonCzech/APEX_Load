// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { TestRunManifest, TestSummary } from '../types'
import { buildQueuedScenarioPreview, buildQueuedScenarioRows } from './testExecutionScenarioModel'
import { useRunSetupConnectivity, type RunSetupConnectivityData } from './useRunSetupConnectivity'
import { buildScenarioSnapshot } from './useExecutionScenarioPreviewModel'
import {
  collectConfiguredLiveTableBindings,
  collectLinkedDataPools,
  collectReferencedSecrets,
  continuityPolicyLabel,
  describeEffectiveTargetUrl,
  extractTransactionNamesFromActions,
  formatScenarioPacingSummary,
  formatScenarioRuntimeValue,
  formatScenarioThinkTimeSummary,
} from './runSetupDetailsModel'
import RunSetupScenarioTab from './RunSetupScenarioTab'
import RunSetupScriptsTab from './RunSetupScriptsTab'
import RunSetupInputsTab from './RunSetupInputsTab'
import RunSetupControllersTab from './RunSetupControllersTab'
import RunSetupDataSourcesTab from './RunSetupDataSourcesTab'

vi.mock('./LoadPlanChart', () => ({ default: () => <div data-testid="load-plan-chart">Planned Load Chart</div> }))
vi.mock('./PreparationControls', () => ({ default: () => <div aria-label="Run preparation">Preparation Controls</div> }))
vi.mock('./TestExecutionInputsCard', () => ({ default: () => <div>Effective Inputs Card</div> }))
vi.mock('./TelemetryPolicy', () => ({ default: () => <section aria-label="Telemetry budget policy">Telemetry Policy</section> }))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const BASE_TEST: TestSummary = {
  id: 'run-setup-1',
  ref_key: 'run-setup-ref',
  name: 'Checkout Setup Inspection',
  status: 'RUNNING',
  project_id: 'proj-1',
  application_id: 'app-1',
  release_id: 'rel-1',
  scenario_id: 'scen-1',
  scenario_mode: 'vuser_driven',
  termination_mode: 'duration',
  duration: '15m',
  total_vusers: 25,
  start_delay: '30s',
  script_shakeout: true,
  resource_baseline: true,
  created_at: '2026-10-01T10:00:00Z',
  started_at: '2026-10-01T10:05:00Z',
  assignment: {
    mode: 'auto',
    failover_policy: 'continue',
    pool_id: 'pool-eu',
  },
  groups: [
    {
      name: 'checkout',
      script_id: 'script-checkout',
      script_name: 'Checkout Flow',
      protocol: 'http',
      vusers: 25,
      ramp_up: '1m',
      ramp_down: '1m',
      initialization: 'at_once',
      linked_data_pools: [
        {
          dataset: 'users',
          pool_id: 'pool-1',
          pool_name: 'Users Pool',
          row_count: 100,
          columns: ['username', 'token'],
          empty_columns: ['token'],
          rows_revision: 'rev-3',
        },
      ],
      declared_live_tables: [
        {
          alias: 'orders',
          scope: 'project',
          project_table_id: 'ptbl-1',
          project_table_name: 'Shared Orders',
          derived: true,
        },
      ],
      resolved_transaction_sla: {
        default_threshold_ms: 500,
        default_threshold_source: 'script',
        default_required_met_pct: 95,
        transactions: {
          SubmitOrder: {
            name: 'SubmitOrder',
            threshold_ms: 450,
            threshold_source: 'script',
            required_met_pct: 99,
          },
        },
      },
    },
  ],
  data_pools: [
    {
      alias: 'orders',
      scope: 'project',
      project_table_id: 'ptbl-1',
      pool_id: 'ptbl-1',
      access_mode: 'live',
      selection_strategy: 'pop',
    },
  ],
}

const BASE_MANIFEST: TestRunManifest = {
  schema_version: 'v1',
  test_id: 'run-setup-1',
  test_name: 'Checkout Setup Inspection',
  ref_key: 'run-setup-ref',
  status: 'RUNNING',
  source: 'live',
  generated_at: '2026-10-01T10:05:05Z',
  identity: {
    project_id: 'proj-1',
    application_id: 'app-1',
    release_id: 'rel-1',
    scenario_id: 'scen-1',
    created_at: '2026-10-01T10:00:00Z',
    started_at: '2026-10-01T10:05:00Z',
  },
  initial_configuration: {
    status: 'QUEUED',
    duration: '15m',
    total_vusers: 20,
    active_vusers: 0,
    start_delay: '30s',
    scenario_mode: 'vuser_driven',
    script_shakeout: true,
    resource_baseline: true,
    baseline_pinned: false,
  },
  current_configuration: {
    status: 'RUNNING',
    duration: '15m',
    total_vusers: 25,
    active_vusers: 25,
    start_delay: '30s',
    scenario_mode: 'vuser_driven',
    script_shakeout: true,
    resource_baseline: true,
    baseline_pinned: false,
    runtime_settings: {
      http: { default_headers: { Authorization: 'Bearer {{secret.API_TOKEN}}' } },
    },
  },
  scripts: [
    {
      group_name: 'checkout',
      script_id: 'script-checkout',
      script_name: 'Checkout Flow',
      protocol: 'http',
      vusers: 25,
      script_version: '2.1.0',
      script_content_revision: 'sha256:abc',
      script_config: { base_url: 'https://api.example.test' },
    },
  ],
  inputs: {
    groups: [
      {
        name: 'checkout',
        group_index: 0,
        script_id: 'script-checkout',
        data: [],
        parameters: [
          {
            name: 'apiSecret',
            effective: { name: 'apiSecret', type: 'secret', scope: 'global', values: ['{{secret.CHECKOUT_KEY}}'] },
          },
        ],
      },
    ],
  },
  load_generators: {
    execution_settings: { general: { default_target: 'local' } },
    generator_shards: [{ group: 'checkout', target: 'gen-a:9090', vusers: 25 }],
  },
  runtime_changes: [],
}

const PREVIEW = buildQueuedScenarioPreview(BASE_TEST)

const EMPTY_CONNECTIVITY: RunSetupConnectivityData = {
  systemInventory: null,
  systemServices: null,
  runMonitors: [],
  projectMonitorSources: [],
  prometheusConnections: [],
  dynatraceConnections: [],
  elkConnections: [],
  elkAccessRestricted: false,
  collectors: [],
  importedDashboards: [],
  reportAutoOutputs: [],
  controllers: null,
  fleetPools: [],
  clusters: [],
  adminTopologyAvailable: false,
}

describe('runSetupDetailsModel and RunSetup tabs', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('extracts transactions, secrets, live table bindings, linked pools, and continuity labels cleanly', () => {
    const names = extractTransactionNamesFromActions([
      { type: 'start_transaction', params: { name: 'Login' } },
      { type: 'if', then_actions: [{ type: 'transaction', name: 'Browse' }] },
    ])
    expect(names).toEqual(['Login', 'Browse'])
    expect(collectLinkedDataPools(BASE_TEST.groups)).toHaveLength(1)
    expect(collectConfiguredLiveTableBindings(BASE_TEST)).toEqual([
      expect.objectContaining({
        alias: 'orders',
        scope: 'project',
        sourceName: 'Shared Orders',
        groups: ['checkout'],
        selectionStrategy: 'pop',
      }),
    ])
    expect(collectReferencedSecrets(BASE_MANIFEST.inputs, BASE_MANIFEST)).toEqual([
      expect.objectContaining({ scope: 'checkout', name: 'CHECKOUT_KEY' }),
      expect.objectContaining({ scope: 'Run default', name: 'API_TOKEN' }),
    ])
    expect(continuityPolicyLabel({ policy: 'continue', armed: true }, 'continue')).toContain('Continue through failover (armed)')
  })

  it('renders Scenario & schedule, Groups & scripts, Data & inputs, Controllers & generators, and External data sources with non-admin fallbacks', async () => {
    await act(async () => root.render(
      <RunSetupScenarioTab
        test={BASE_TEST}
        manifest={BASE_MANIFEST}
        manifestError=""
        manifestLoading={false}
        onReloadManifest={vi.fn(async () => undefined)}
        canManageTests
        queuedScenarioPreview={PREVIEW}
        snapshotSource="immutable_manifest"
        groupColors={['#2563eb']}
      />,
    ))
    expect(container.textContent).toContain('run-setup-ref')
    expect(container.textContent).toContain('SubmitOrder')
    expect(container.textContent).toContain('450 ms')

    await act(async () => root.render(
      <RunSetupScriptsTab
        test={BASE_TEST}
        manifest={BASE_MANIFEST}
        queuedScenarioRows={[]}
        snapshotLoading={false}
        snapshotError=""
        onEditScript={vi.fn()}
      />,
    ))
    expect(container.textContent).toContain('Checkout Flow')
    expect(container.textContent).toContain('https://api.example.test (script)')

    await act(async () => root.render(
      <RunSetupInputsTab
        test={BASE_TEST}
        manifest={BASE_MANIFEST}
        canManageTests
      />,
    ))
    expect(container.textContent).toContain('Users Pool')
    expect(container.textContent).toContain('Shared Orders')
    expect(container.textContent).toContain('CHECKOUT_KEY')

    await act(async () => root.render(
      <RunSetupControllersTab
        test={BASE_TEST}
        manifest={BASE_MANIFEST}
        manifestError=""
        manifestLoading={false}
        connectivity={EMPTY_CONNECTIVITY}
        connectivityLoading={false}
        onReloadConnectivity={vi.fn()}
      />,
    ))
    expect(container.textContent).toContain('gen-a:9090')
    expect(container.textContent).toContain('No generator target records available.')

    await act(async () => root.render(
      <RunSetupDataSourcesTab
        test={BASE_TEST}
        manifest={BASE_MANIFEST}
        connectivity={{ ...EMPTY_CONNECTIVITY, elkAccessRestricted: true }}
        connectivityLoading={false}
        connectivityErrors={{}}
        onReloadConnectivity={vi.fn()}
        currentHash="#/test/run-setup-1?tab=datasources&projectId=proj-1"
      />,
    ))
    expect(container.textContent).toContain('Telemetry Policy')
    expect(container.textContent).toContain('Full Elasticsearch/OpenSearch connection definitions require Editor or Admin permissions')
    expect(container.querySelector<HTMLAnchorElement>('a')?.getAttribute('href')).toBe('#/monitoring?projectId=proj-1')
  })

  it('names the Appium built-in transition SLA in the configured goals', async () => {
    const appiumTest: TestSummary = {
      ...BASE_TEST,
      groups: [{
        ...BASE_TEST.groups![0],
        protocol: 'appium',
        resolved_transaction_sla: {
          default_threshold_ms: 2000,
          default_threshold_source: 'builtin',
          default_required_met_pct: 95,
          default_required_met_pct_source: 'builtin',
          transitions_only: true,
        },
      }],
    }
    await act(async () => root.render(
      <RunSetupScenarioTab
        test={appiumTest}
        manifest={BASE_MANIFEST}
        manifestError=""
        manifestLoading={false}
        onReloadManifest={vi.fn(async () => undefined)}
        canManageTests
        queuedScenarioPreview={PREVIEW}
        snapshotSource="summary"
        groupColors={['#2563eb']}
      />,
    ))
    const goalsCardText = container.querySelector('[aria-label="Configured goals and SLA rules"]')?.textContent || ''
    expect(goalsCardText).toContain('Each device transition')
    expect(goalsCardText).toContain('2,000 ms')
    expect(goalsCardText).toContain('Built-in (Appium)')
    expect(goalsCardText).not.toContain('All named transactions')

    // Authored entries beside the built-in: the built-in row stays, and an
    // entry inheriting its target reads as the built-in.
    const mixedTest: TestSummary = {
      ...appiumTest,
      groups: [{
        ...appiumTest.groups![0],
        resolved_transaction_sla: {
          ...appiumTest.groups![0].resolved_transaction_sla!,
          transactions: {
            Launch: { name: 'Launch', threshold_ms: 8000, threshold_source: 'script', required_met_pct: 95 },
            Results: { name: 'Results', threshold_ms: 2000, threshold_source: 'builtin', required_met_pct: 80, required_met_pct_source: 'script' },
            Scroll: { name: 'Scroll', disabled: true },
          },
        },
      }],
    }
    await act(async () => root.render(
      <RunSetupScenarioTab
        test={mixedTest}
        manifest={BASE_MANIFEST}
        manifestError=""
        manifestLoading={false}
        onReloadManifest={vi.fn(async () => undefined)}
        canManageTests
        queuedScenarioPreview={PREVIEW}
        snapshotSource="summary"
        groupColors={['#2563eb']}
      />,
    ))
    const rows = Array.from(container.querySelectorAll('[aria-label="Configured goals and SLA rules"] tbody tr')).map(row => row.textContent || '')
    expect(rows.some(row => row.includes('Launch') && row.includes('8,000 ms') && row.includes('script'))).toBe(true)
    expect(rows.some(row => row.includes('Results') && row.includes('80%') && row.includes('Built-in (Appium)'))).toBe(true)
    expect(rows.some(row => row.includes('Each device transition') && row.includes('2,000 ms') && row.includes('Built-in (Appium)'))).toBe(true)
    expect(rows.some(row => row.includes('Scroll'))).toBe(false)
    expect(rows.some(row => row.includes('builtin'))).toBe(false)
    expect(container.querySelector('[data-testid="run-setup-builtin-transition-hint"]')).toBeNull()
  })

  it('hints at per-action transactions instead of a built-in row when the Appium script has no per-step transactions', async () => {
    const iterationOnlyTest: TestSummary = {
      ...BASE_TEST,
      groups: [{
        ...BASE_TEST.groups![0],
        protocol: 'appium',
        no_device_transition_transactions: true,
        resolved_transaction_sla: {
          default_threshold_ms: 2000,
          default_threshold_source: 'builtin',
          default_required_met_pct: 95,
          default_required_met_pct_source: 'builtin',
          transitions_only: true,
          transactions: {
            Launch: { name: 'Launch', threshold_ms: 8000, threshold_source: 'script', required_met_pct: 95 },
            Results: { name: 'Results', threshold_ms: 2000, threshold_source: 'builtin', required_met_pct: 80, required_met_pct_source: 'script' },
          },
        },
      }],
    }
    await act(async () => root.render(
      <RunSetupScenarioTab
        test={iterationOnlyTest}
        manifest={BASE_MANIFEST}
        manifestError=""
        manifestLoading={false}
        onReloadManifest={vi.fn(async () => undefined)}
        canManageTests
        queuedScenarioPreview={PREVIEW}
        snapshotSource="summary"
        groupColors={['#2563eb']}
      />,
    ))
    const goalsCard = container.querySelector('[aria-label="Configured goals and SLA rules"]')
    const goalsCardText = goalsCard?.textContent || ''
    expect(goalsCardText).not.toContain('Each device transition')
    expect(goalsCardText).not.toContain('Built-in (Appium)')
    // An entry inheriting the built-in judges nothing here either; an
    // authored target still judges the iteration-only group's rows.
    const rows = Array.from(goalsCard?.querySelectorAll('tbody tr') || []).map(row => row.textContent || '')
    expect(rows.some(row => row.includes('Results'))).toBe(false)
    expect(rows.some(row => row.includes('Launch') && row.includes('8,000 ms'))).toBe(true)
    const hint = goalsCard?.querySelector('[data-testid="run-setup-builtin-transition-hint"]')?.textContent || ''
    expect(hint).toContain(BASE_TEST.groups![0].name)
    expect(hint).toContain('no per-step transactions')
    expect(hint).toContain('Set Auto transactions to Per action')
  })

  it('shows a goal run\'s planned VUsers and peak target, or its starting VUsers when it has no calibration', async () => {
    const goalTest = {
      ...BASE_TEST,
      scenario_mode: 'goal_oriented',
      duration: '1m',
      start_delay: undefined,
      resource_baseline: false,
      total_vusers: 2,
      groups: [{ ...BASE_TEST.groups![0], name: 'checkout', vusers: 2, ramp_up: undefined, ramp_down: undefined }],
      traffic_profile: {
        version: 1,
        runtime_target: 'tps',
        mappings: [{ group_name: 'checkout', points: [
          { offset_ms: 0, target: 5 }, { offset_ms: 15000, target: 10 }, { offset_ms: 30000, target: 5 }, { offset_ms: 45000, target: 10 },
        ] }],
      },
      goal_config: { calibration: { groups: { checkout: {
        group: 'checkout', transactions_per_iter: 5, step1_tps: 1, step1_iter_ms: 1000, step1_art_ms: 200, pacing_applied: true, applied_cycle_ms: 2500,
      } } } },
    } as unknown as TestSummary
    const renderTab = (test: TestSummary) => act(async () => root.render(
      <RunSetupScenarioTab
        test={test}
        manifest={null}
        manifestError=""
        manifestLoading={false}
        onReloadManifest={vi.fn(async () => undefined)}
        canManageTests
        queuedScenarioPreview={buildQueuedScenarioPreview(test)}
        snapshotSource="immutable_manifest"
        groupColors={['#2563eb']}
      />,
    ))
    await renderTab(goalTest)
    // 10 TPS at 2 TPS a VUser plus the reserve, held through the 5 TPS dips.
    expect(container.textContent).toContain('6 planned VUsers at peak')
    expect(container.textContent).toContain('Peak target 10 TPS')
    expect(container.textContent).toContain('kept for about a minute after it falls')
    expect(container.textContent).not.toContain('2 planned VUsers')

    await renderTab({ ...goalTest, goal_config: {} } as TestSummary)
    expect(container.textContent).toContain('2 starting VUsers')
    expect(container.textContent).toContain('A calibrated run shows its planned VUsers here')
    expect(container.textContent).not.toContain('planned VUsers at peak')
  })

  it('preserves Declared transactions when buildQueuedScenarioRows has run_snapshot alongside library script and supports live-table section focus', async () => {
    const rows = buildQueuedScenarioRows(
      BASE_TEST,
      {
        'script-checkout': {
          id: 'script-checkout',
          name: 'Checkout Flow',
          protocol: 'http',
          source: 'library',
          script: {
            config: { base_url: 'https://library.example.test' },
            actions: [{ type: 'transaction', name: 'PlaceOrder' }],
          },
        },
      },
      {
        checkout: {
          id: 'script-checkout',
          name: 'Checkout Flow',
          protocol: 'http',
          source: 'run_snapshot',
          script: { config: { base_url: 'https://api.example.test' } },
        },
      },
    )
    expect(rows[0]?.detail?.source).toBe('run_snapshot')

    await act(async () => root.render(
      <RunSetupScriptsTab
        test={BASE_TEST}
        manifest={BASE_MANIFEST}
        queuedScenarioRows={rows}
        snapshotLoading={false}
        snapshotError=""
        onEditScript={vi.fn()}
      />,
    ))
    expect(container.textContent).toContain('Declared transactions')
    expect(container.textContent).toContain('PlaceOrder')

    const onFocusHandled = vi.fn()
    await act(async () => root.render(
      <RunSetupInputsTab
        test={BASE_TEST}
        manifest={BASE_MANIFEST}
        canManageTests
        focusLiveTables
        onFocusLiveTablesHandled={onFocusHandled}
      />,
    ))
    expect(onFocusHandled).toHaveBeenCalledTimes(1)
    expect(document.activeElement?.id).toBe('live-tables-config')
  })

  it('surfaces HTTP 500 connectivity errors on controllers, fleetPools, and clusters', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input)
      if (url.includes('/system/controllers') || url.includes('/fleet/pools') || url.includes('/system/clusters')) {
        return new Response(JSON.stringify({ error: 'backend failure' }), { status: 500, headers: { 'Content-Type': 'application/json' } })
      }
      return new Response('{}', { status: 404, headers: { 'Content-Type': 'application/json' } })
    })

    let latestErrors: Record<string, string | undefined> = {}
    function Harness() {
      const conn = useRunSetupConnectivity(BASE_TEST, BASE_MANIFEST)
      latestErrors = conn.errors
      return <div data-loading={String(conn.loading)} />
    }

    await act(async () => root.render(<Harness />))
    for (let i = 0; i < 40 && !latestErrors.controllers; i += 1) {
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 15)) })
    }
    expect(latestErrors.controllers).toBeTruthy()
    expect(latestErrors.fleetPools).toBeTruthy()
    expect(latestErrors.clusters).toBeTruthy()
    vi.restoreAllMocks()
  })

  it('reads partial runtime override rows safely without leaking unapplied sections or hiding DataSources errors', async () => {
    const partialTest: TestSummary = {
      ...BASE_TEST,
      runtime_settings: {
        override_fields: ['log.level'],
        base_url: 'https://unapplied.example.test',
        pacing: { type: 'fixed_delay', delay_ms: 999 },
        log: { level: 'verbose' },
      } as unknown as TestSummary['runtime_settings'],
    }
    expect(formatScenarioPacingSummary(partialTest)).toBe('Script default')
    expect(formatScenarioRuntimeValue(partialTest, 'log.level')).toBe('verbose')
    expect(describeEffectiveTargetUrl(partialTest.groups[0], undefined, partialTest)).toBe('Defined per action / unset')

    await act(async () => root.render(
      <RunSetupDataSourcesTab
        test={BASE_TEST}
        manifest={BASE_MANIFEST}
        connectivity={EMPTY_CONNECTIVITY}
        connectivityLoading={false}
        connectivityErrors={{
          projectMonitorSources: 'Monitor sources HTTP 500',
          importedDashboards: 'Dashboards HTTP 500',
          reportAutoOutputs: 'Auto outputs HTTP 500',
          systemServices: 'System services HTTP 500',
        }}
        onReloadConnectivity={vi.fn()}
      />,
    ))
    expect(container.textContent).toContain('Project monitor sources unavailable: Monitor sources HTTP 500')
    expect(container.textContent).toContain('Imported dashboards unavailable: Dashboards HTTP 500')
    expect(container.textContent).toContain('Report auto-outputs unavailable: Auto outputs HTTP 500')
    expect(container.textContent).toContain('Platform service endpoints unavailable: System services HTTP 500')
    expect(container.textContent).not.toContain('None configured')
    expect(container.textContent).not.toContain('No external monitor sources bound to this run.')

    const immutableManifest = {
      ...BASE_MANIFEST,
      initial_configuration_provenance: { immutable: true },
      initial_configuration: {
        runtime_settings: { base_url: 'https://initial.example.test' },
        groups: [{ ...BASE_TEST.groups[0], runtime_settings: undefined }],
      },
      current_configuration: {
        runtime_settings: { base_url: 'https://current.example.test' },
        groups: [{ ...BASE_TEST.groups[0], runtime_settings: undefined }],
      },
    } as unknown as TestRunManifest
    expect(describeEffectiveTargetUrl(BASE_TEST.groups[0], immutableManifest, BASE_TEST)).toBe('https://initial.example.test (run default)')

    const mutableManifest = {
      ...immutableManifest,
      initial_configuration_provenance: { immutable: false },
    } as unknown as TestRunManifest
    expect(describeEffectiveTargetUrl(BASE_TEST.groups[0], mutableManifest, BASE_TEST)).toBe('https://current.example.test (run default)')

    const clearedScenarioTest: TestSummary = {
      ...BASE_TEST,
      runtime_settings: {
        override_fields: ['base_url', 'pacing.delay_ms', 'think_time.min_ms'],
        base_url: '',
        pacing: { delay_ms: 500 },
        think_time: { min_ms: 500 },
      } as unknown as TestSummary['runtime_settings'],
    }
    const scriptDetail = {
      script: { id: 'script-1', name: 'Buyers', config: { base_url: 'https://script.example.test' } },
    } as unknown as Parameters<typeof describeEffectiveTargetUrl>[3]
    expect(describeEffectiveTargetUrl(BASE_TEST.groups[0], undefined, { ...BASE_TEST, runtime_settings: undefined }, scriptDetail)).toBe('https://script.example.test (script)')
    expect(describeEffectiveTargetUrl(clearedScenarioTest.groups[0], undefined, clearedScenarioTest, scriptDetail)).toBe('Cleared by run default')
    expect(formatScenarioPacingSummary(clearedScenarioTest)).toBe('script pacing with overridden fields')
    expect(formatScenarioThinkTimeSummary(clearedScenarioTest)).toBe('script think time with overridden fields')

    const clearedGroup: TestSummary['groups'][number] = {
      ...BASE_TEST.groups[0],
      runtime_settings: {
        override_fields: ['base_url'],
        base_url: '',
      } as unknown as TestSummary['runtime_settings'],
    }
    expect(describeEffectiveTargetUrl(clearedGroup, undefined, BASE_TEST, scriptDetail)).toBe('Cleared by group override')

    // When a manifest exists and omits a group's runtime row, live group.runtime_settings must not leak in.
    const liveLeakingGroup: TestSummary['groups'][number] = {
      ...BASE_TEST.groups[0],
      name: 'checkout',
      runtime_settings: { base_url: 'https://live-leak.example.test' },
    }
    const manifestWithoutGroupRow = {
      ...immutableManifest,
      initial_configuration: {
        runtime_settings: undefined,
        groups: [{ ...BASE_TEST.groups[0], name: 'other-group', runtime_settings: undefined }],
      },
    } as unknown as TestRunManifest
    expect(describeEffectiveTargetUrl(liveLeakingGroup, manifestWithoutGroupRow, BASE_TEST, scriptDetail)).toBe('https://api.example.test (script)')

    // Target base URL is omitted for protocols where config.base_url does not apply (e.g. database).
    const dbTest: TestSummary = {
      ...BASE_TEST,
      groups: [
        {
          ...BASE_TEST.groups[0],
          name: 'db-workers',
          protocol: 'database',
          script_id: 'script-db',
          script_name: 'DB Queries',
        },
      ],
    }
    const dbManifest: TestRunManifest = {
      ...BASE_MANIFEST,
      scripts: [
        {
          group_name: 'db-workers',
          script_id: 'script-db',
          script_name: 'DB Queries',
          protocol: 'database',
          vusers: 10,
        },
      ],
    }
    await act(async () => root.render(
      <RunSetupScriptsTab
        test={dbTest}
        manifest={dbManifest}
        queuedScenarioRows={[]}
        snapshotLoading={false}
        snapshotError=""
        onEditScript={vi.fn()}
      />,
    ))
    expect(container.textContent).toContain('DB Queries')
    expect(container.textContent).not.toContain('Target base URL')

    // RunSetupScriptsTab must not leak live test.runtime_settings or group.runtime_settings when a manifest exists and omits them.
    const isolatedTest: TestSummary = {
      ...BASE_TEST,
      runtime_settings: {
        base_url: 'https://live-scenario-leak.example.test',
      },
      groups: [
        {
          ...BASE_TEST.groups[0],
          runtime_settings: {
            base_url: 'https://live-group-leak.example.test',
          },
        },
      ],
    }
    const isolatedManifest: TestRunManifest = {
      ...BASE_MANIFEST,
      initial_configuration: {
        ...BASE_MANIFEST.initial_configuration,
        runtime_settings: undefined,
        groups: [],
      },
      current_configuration: {
        ...BASE_MANIFEST.current_configuration,
        runtime_settings: undefined,
        groups: [],
      },
    }
    await act(async () => root.render(
      <RunSetupScriptsTab
        test={isolatedTest}
        manifest={isolatedManifest}
        queuedScenarioRows={[]}
        snapshotLoading={false}
        snapshotError=""
        onEditScript={vi.fn()}
      />,
    ))
    expect(container.textContent).not.toContain('https://live-scenario-leak.example.test')
    expect(container.textContent).not.toContain('https://live-scenario-leak.example.test')
    expect(container.textContent).not.toContain('https://live-group-leak.example.test')

    // buildScenarioSnapshot + RunSetupScenarioTab never leak live test.groups SLAs, runtime_settings, or goal_config under an immutable manifest.
    const liveLeakingTest: TestSummary = {
      ...BASE_TEST,
      scenario_mode: 'goal_oriented',
      goal_config: {
        target_average_tps: 100,
        transaction_response_time_sla_ms: 888,
      },
      runtime_settings: { base_url: 'https://live-scenario.example.test' },
      groups: [
        {
          ...BASE_TEST.groups[0],
          resolved_transaction_sla: {
            default_required_met_pct: 95,
            transactions: {
              LiveMutatedTx: { name: 'LiveMutatedTx', threshold_ms: 999, threshold_source: 'live' },
            },
          },
        },
      ],
    }
    const immutableSnapshotManifest: TestRunManifest = {
      ...BASE_MANIFEST,
      initial_configuration_provenance: { source: 'archive_provenance', immutable: true },
      initial_configuration: {
        ...BASE_MANIFEST.initial_configuration,
        goal_config: undefined,
        runtime_settings: undefined,
        groups: [],
      },
      current_configuration: {
        ...BASE_MANIFEST.current_configuration,
        goal_config: { target_average_tps: 100, transaction_response_time_sla_ms: 888 },
      },
    }
    const snap = buildScenarioSnapshot(liveLeakingTest, immutableSnapshotManifest)!
    expect(snap.goal_config).toBeUndefined()
    expect(snap.runtime_settings).toBeUndefined()
    expect(snap.groups).toEqual([])
    await act(async () => root.render(
      <RunSetupScenarioTab
        test={liveLeakingTest}
        manifest={immutableSnapshotManifest}
        manifestError=""
        manifestLoading={false}
        onReloadManifest={vi.fn(async () => undefined)}
        canManageTests
        queuedScenarioPreview={PREVIEW}
        snapshotSource="immutable_manifest"
        groupColors={['#2563eb']}
      />,
    ))
    const goalsCardText = container.querySelector('[aria-label="Configured goals and SLA rules"]')?.textContent || ''
    expect(goalsCardText).not.toContain('LiveMutatedTx')
    expect(goalsCardText).not.toContain('888')
    expect(goalsCardText).not.toContain('Target average TPS')

    // RunSetupScriptsTab falls back to manifestScript.protocol when group.protocol is empty.
    const manifestProtoTest: TestSummary = {
      ...BASE_TEST,
      groups: [{ ...BASE_TEST.groups[0], name: 'db-manifest-only', protocol: '' }],
    }
    const manifestProtoManifest: TestRunManifest = {
      ...BASE_MANIFEST,
      scripts: [{ group_name: 'db-manifest-only', script_id: 's-db', script_name: 'DB Only', protocol: 'database', vusers: 5 }],
    }
    await act(async () => root.render(
      <RunSetupScriptsTab
        test={manifestProtoTest}
        manifest={manifestProtoManifest}
        queuedScenarioRows={[]}
        snapshotLoading={false}
        snapshotError=""
        onEditScript={vi.fn()}
      />,
    ))
    expect(container.textContent).toContain('DATABASE')
    expect(container.textContent).not.toContain('Target base URL')
  })
})
