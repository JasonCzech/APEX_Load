// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { TestRunManifest } from '../types'
import { downloadBlob } from '../utils/fileUtils'
import TestExecutionManifestCard from './TestExecutionManifestCard'

vi.mock('../utils/fileUtils', () => ({
  downloadBlob: vi.fn(),
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('TestExecutionManifestCard', () => {
  let container: HTMLDivElement
  let root: Root
  let writeText: ReturnType<typeof vi.fn>

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    vi.mocked(downloadBlob).mockResolvedValue('saved')
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
    vi.useRealTimers()
  })

  it('renders manifest sections and supports JSON copy and download', async () => {
    await renderCard(makeManifest())

    expect(container.textContent).toContain('Test manifest')
    expect(container.textContent).toContain('Checkout Run')
    expect(container.textContent).toContain('Initial configuration')
    expect(container.textContent).toContain('Current configuration')
    expect(container.textContent).toContain('Scripts & groups')
    expect(container.textContent).toContain('Checkout Flow')
    // The group's initialization reads as the group editors name it.
    const cells = Array.from(container.querySelectorAll('td')).map(cell => cell.textContent)
    expect(cells).toContain('At runtime')
    expect(cells).not.toContain('at_runtime')
    expect(container.textContent).toContain('Load generators')
    expect(container.textContent).toContain('generator-a')
    expect(container.textContent).toContain('Runtime changes')
    expect(container.textContent).toContain('VUsers changed')
    expect(container.textContent).toContain('Data quality')
    expect(container.textContent).toContain('older archive warning')

    await click(buttonNamed('Copy JSON'))
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('"test_id": "test-1"'))
    expect(container.textContent).toContain('Copied')

    await click(buttonNamed('Download JSON'))
    expect(downloadBlob).toHaveBeenCalledTimes(1)
    expect(vi.mocked(downloadBlob).mock.calls[0][1]).toBe('apexload-test-manifest-run-20260607-001.json')
  })

  it('shows runtime empty state and load errors', async () => {
    await renderCard({ ...makeManifest(), runtime_changes: [] }, { error: 'Unable to load audit events' })

    expect(container.textContent).toContain('Unable to load audit events')
    expect(container.textContent).toContain('No runtime changes recorded.')
  })

  it('falls back to a safe download filename when older manifests lack run labels', async () => {
    const manifest = {
      ...makeManifest(),
      test_id: undefined,
      ref_key: undefined,
      test_name: undefined,
    } as unknown as TestRunManifest

    await renderCard(manifest)
    await click(buttonNamed('Download JSON'))

    expect(vi.mocked(downloadBlob).mock.calls[0][1]).toBe('apexload-test-manifest-test-run.json')
  })

  it('surfaces a native manifest save failure', async () => {
    vi.mocked(downloadBlob).mockRejectedValueOnce(new Error('disk is full'))

    await renderCard(makeManifest())
    await click(buttonNamed('Download JSON'))

    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Could not save the test manifest: disk is full')
  })

  it('shows unavailable feedback when clipboard copy does not settle', async () => {
    vi.useFakeTimers()
    writeText.mockReturnValue(new Promise<void>(() => {}))

    await renderCard(makeManifest())
    await click(buttonNamed('Copy JSON'))

    expect(container.textContent).toContain('Copying…')

    await act(async () => {
      vi.advanceTimersByTime(1500)
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Copy unavailable')
  })

  it('highlights groups whose continue-on-error setting diverges from the scenario policy', async () => {
    await renderCard({
      ...makeManifest(),
      continue_on_error: {
        scenario_value: true,
        scenario_explicit: false,
        conflicts: [{
          group_name: 'search',
          script_id: 'script-2',
          script_name: 'Search',
          effective: false,
          source: 'group',
          detail: 'continue-on-error conflict: group "search" runs disabled',
        }],
      },
    })

    expect(container.textContent).toContain('Continue on error')
    expect(container.textContent).toContain('scenario default')
    expect(container.textContent).toContain('search')
    expect(container.textContent).toContain('Group runtime settings')
  })

  it('reports agreement when no group diverges from the scenario policy', async () => {
    await renderCard({
      ...makeManifest(),
      continue_on_error: { scenario_value: false, scenario_explicit: true },
    })

    expect(container.textContent).toContain('set in the scenario settings')
    expect(container.textContent).toContain('Every group matches the scenario policy.')
  })

  it.each([false, true])('reports the frozen dedicated Java placement and reservation (compact: %s)', async compact => {
    const manifest = makeManifest()
    manifest.load_generators.generator_shards![0].java_host = { contract: 'apexload.java-placement/v1', mode: 'dedicated', containment: 'execution_pod', profile: { profile_id: 'approved', script_sha256: 'a'.repeat(64), configuration_sha256: 'b'.repeat(64), policy_sha256: 'c'.repeat(64), memory_bytes: 268435456, preparation_ms: 120000, max_run_ms: 3600000, invocation_ms: 30000 }, preparation_ms: 120000, run_lifetime_ms: 600000, max_hosts: 25, max_vusers: 25, reservation_id: 'reservation-opaque', prepared_vusers: 4, admitted_vusers: 2 }
    await renderCard(manifest, { compact })
    expect(container.textContent).toContain('dedicated · execution_pod · approved')
    expect(container.textContent).toContain('reservation-opaque')
    expect(container.textContent).toContain('Prepared / admitted sessions4 / 2')
  })

  it.each([false, true])('shows processor reservations without treating missing admission as zero (compact: %s)', async compact => {
    const manifest = makeManifest()
    const shard = manifest.load_generators.generator_shards![0]
    shard.runtime_resource_claim = { contract: 'eventhubs_processor_reservations_v1', protocol: 'eventhubs', peak_vusers: 2, requested: { processors: 2, workers: 8, max_partitions_per_processor: 4 } }
    await renderCard(manifest, { compact })
    expect(container.textContent).toContain('Requested processors / workers2 / 8')
    expect(container.textContent).toContain('Admitted processors / workersUnavailable / Unavailable')
    expect(container.textContent).toContain('Unconfirmed')
    shard.runtime_resource_admission = { claim: shard.runtime_resource_claim, current: true, admitted: { processors: 2, workers: 8, max_partitions_per_processor: 4 } }
    await renderCard(manifest, { compact })
    expect(container.textContent).toContain('Admitted processors / workers2 / 8')
    expect(container.textContent).toContain('Confirmed at reservation')
  })

  it.each([false, true])('reports each generator shared-JVM outcome in plain language (compact: %s)', async compact => {
    const manifest = makeManifest()
    manifest.load_generators.generator_shards = [
      { group: 'buyers', target: 'generator-a', vusers: 2500, java_vm: { mode: 'shared', jvms: 10, vusers_per_jvm: 250, warnings: ['shared_jvm_script_heap_ignored'] } },
      { group: 'buyers', target: 'generator-b', vusers: 20, java_vm: { mode: 'dedicated', reason: 'shared_jvm_native_code_detected' } },
      { group: 'buyers', target: 'generator-c', vusers: 20, java_vm: { mode: 'dedicated', reason: 'shared_jvm_future_code' } },
    ]
    await renderCard(manifest, { compact })
    expect(container.textContent).toContain('Shared JVMs · 10 JVMs, up to 250 VUsers each')
    expect(container.textContent).toContain("Script heap settings replaced by the runner's shared-JVM heap")
    expect(container.textContent).toContain('One JVM per VUser (shared JVMs not used: native code found in the script jars)')
    // An unknown code from a newer generator is shown as received, never hidden.
    expect(container.textContent).toContain('One JVM per VUser (shared JVMs not used: shared_jvm_future_code)')
  })

  it('omits the Java VMs section for runs without shared-JVM groups', async () => {
    await renderCard(makeManifest(), { compact: true })
    expect(container.querySelector('[aria-label="Java VMs"]')).toBeNull()
  })

  it.each([false, true])('shows the effective runtime settings the run started with from the immutable initial configuration (compact: %s)', async compact => {
    const manifest = makeManifest()
    manifest.initial_configuration_provenance = { source: 'archive_provenance', immutable: true }
    manifest.initial_configuration.groups = [{
      name: 'buyers', script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'soap', vusers: 10,
      runtime_settings: { soap: { version: '1.2', ws_security: { username_token: { password: '[REDACTED]' } } }, override_fields: ['soap.version', 'soap.ws_security.username_token.password'] } as never,
    }]
    manifest.initial_configuration.runtime_settings = { base_url: 'https://initial.example.test', http: { tls: { max_version: '1.2' } }, override_fields: ['base_url', 'http.tls.max_version'] } as never
    manifest.current_configuration.runtime_settings = { base_url: 'https://later.example.test' }
    await renderCard(manifest, { compact })

    const view = container.querySelector('[data-testid="effective-runtime-settings"]')
    expect(view).toBeTruthy()
    if (!view) return
    const row = (path: string) => view.querySelector(`[data-runtime-path="${path}"]`)
    expect(row('soap.version')?.getAttribute('data-provenance')).toBe('group_override')
    expect(row('base_url')?.textContent).toContain('https://initial.example.test')
    expect(row('base_url')?.getAttribute('data-provenance')).toBe('scenario_default')
    expect(row('http.tls.max_version')?.textContent).toContain('1.2')
    expect(row('soap.ws_security.username_token.password')?.textContent).toContain('Stored secret (hidden)')
    expect(view.textContent).not.toContain('later.example.test')
    expect(view.textContent).not.toContain('[REDACTED]')
    expect(container.textContent).toContain('Resolved from the configuration the run started with, which cannot change.')
  })

  it("lists every setting with its source from the script config the run recorded", async () => {
    const manifest = makeManifest()
    manifest.initial_configuration_provenance = { source: 'archive_provenance', immutable: true }
    manifest.initial_configuration.runtime_settings = { http: { connect_timeout_ms: 5000 }, override_fields: ['http.connect_timeout_ms'] } as never
    manifest.scripts = [{ ...manifest.scripts![0], group_name: 'buyers', script_version: '3.2.0', script_config: { base_url: 'https://shop.example.test', http: { request_timeout_ms: 45000 } } as never }]
    await renderCard(manifest)

    const view = container.querySelector('[data-testid="effective-runtime-settings"]')!
    expect(view.querySelector('h4')?.textContent).toBe('Effective runtime settings')
    expect(container.querySelector('[aria-label="Effective runtime settings"]')).toBeTruthy()
    const toggle = view.querySelector<HTMLInputElement>('[data-testid="effective-runtime-show-all"]')!
    expect(toggle.closest('label')?.textContent).toBe('Show all effective settings')
    await act(async () => toggle.click())
    const row = (path: string) => view.querySelector(`[data-runtime-path="${path}"]`)
    expect(row('http.connect_timeout_ms')?.getAttribute('data-provenance')).toBe('scenario_default')
    expect(row('http.request_timeout_ms')?.getAttribute('data-provenance')).toBe('script')
    expect(row('http.idle_timeout_ms')?.getAttribute('data-provenance')).toBe('engine_default')
    expect(view.textContent).not.toContain('Not recorded for this run')
    expect(container.textContent).toContain('Version 3.2.0')
  })

  it('resolves a mutable manifest from its current configuration', async () => {
    const manifest = makeManifest()
    manifest.current_configuration.runtime_settings = { log_level: 'debug' }
    await renderCard(manifest)
    const level = container.querySelector('[data-testid="effective-runtime-settings"] [data-runtime-path="log.level"]')
    expect(level?.textContent).toContain('debug')
    expect(container.textContent).toContain('Resolved from the current configuration; the configuration the run started with could not be verified as unchanged.')
  })

  it('shows the run inputs in full and compact views', async () => {
    const manifest: TestRunManifest = {
      ...makeManifest(),
      inputs: {
        groups: [{
          name: 'Checkout',
          group_index: 0,
          script_id: 'script-1',
          data: [{ alias: 'users', source: 'data_pool', pool_name: 'Customers', strategy: 'sequential' }],
          parameters: [],
        }],
      },
    }
    await renderCard(manifest)
    expect(container.textContent).toContain('Inputs')
    expect(container.textContent).toContain('Data pool Customers')

    await renderCard(manifest, { compact: true })
    expect(container.textContent).toContain('Inputs')
    expect(container.textContent).toContain('Data pool Customers')
  })

  it('says when a manifest carries no inputs snapshot', async () => {
    await renderCard(makeManifest())
    expect(container.textContent).toContain('No inputs recorded.')
  })

  it('offers a refresh when there is no manifest', async () => {
    const onReload = vi.fn().mockResolvedValue(undefined)
    await renderCard(null, { onReload })
    expect(container.textContent).toContain('No manifest available.')
    expect(container.textContent).toContain('The run has no stored manifest to show.')
    await click(buttonNamed('Refresh'))
    expect(onReload).toHaveBeenCalledOnce()
  })

  it.each([false, true])('renders stop_at in Run identity when set (compact: %s)', async compact => {
    const manifest = makeManifest()
    manifest.identity.stop_at = '2026-06-07T14:30:00Z'
    await renderCard(manifest, { compact })
    expect(container.textContent).toContain('Stop time')
  })

  async function renderCard(
    manifest: TestRunManifest | null,
    options: { error?: string; loading?: boolean; compact?: boolean; onReload?: () => Promise<void> } = {},
  ) {
    await act(async () => {
      root.render(
        <TestExecutionManifestCard
          manifest={manifest}
          compact={options.compact}
          error={options.error || ''}
          loading={options.loading || false}
          onReload={options.onReload ?? vi.fn()}
        />,
      )
    })
  }

  function buttonNamed(label: string) {
    const button = Array.from(container.querySelectorAll('button')).find(button => button.textContent === label)
    expect(button).toBeTruthy()
    return button as HTMLButtonElement
  }

  async function click(element: HTMLElement) {
    await act(async () => {
      element.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    })
  }
})

function makeManifest(): TestRunManifest {
  return {
    schema_version: 'apexload.test_manifest.v1',
    test_id: 'test-1',
    ref_key: 'RUN-20260607-001',
    test_name: 'Checkout Run',
    status: 'RUNNING',
    source: 'live',
    generated_at: '2026-06-07T14:10:00Z',
    identity: {
      application_id: 'app-1',
      release_id: 'rel-1',
      scenario_id: 'scenario-1',
      project_id: 'project-1',
      created_at: '2026-06-07T14:00:00Z',
      started_at: '2026-06-07T14:01:00Z',
      started_by_display_name: 'Ops User',
    },
    initial_configuration: {
      status: 'RUNNING',
      duration: '5m0s',
      total_vusers: 10,
      start_delay: '30s',
      scenario_mode: 'vuser_driven',
      script_shakeout: true,
      resource_baseline: true,
      groups: [{ name: 'buyers', script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 10 }],
      runtime_settings: { log_level: 'standard' },
    },
    current_configuration: {
      status: 'RUNNING',
      duration: '10m0s',
      total_vusers: 25,
      active_vusers: 22,
      scenario_mode: 'vuser_driven',
      groups: [{ name: 'buyers', script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 25, ramp_up: '1m', ramp_down: '30s' }],
    },
    scripts: [
      { group_name: 'buyers', script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 25, ramp_up: '1m', ramp_down: '30s', initialization: 'at_runtime' },
    ],
    load_generators: {
      assignment: { mode: 'specific_hosts', selected_targets: ['generator-a'], shard_strategy: 'capacity_weighted' },
      generator_shards: [{ group: 'buyers', target: 'generator-a', vusers: 25, shard_strategy: 'capacity_weighted' }],
      generator_inventory: [{
        target: 'generator-a',
        generator_id: 'gen-a',
        status: 'ready',
        available_capacity: 1000,
        active_vusers: 25,
        cpu_percent: 20,
        memory_bytes: 1024,
        goroutine_count: 50,
        cpu_limit_cores: 4,
        memory_limit_bytes: 8589934592,
        max_vusers: 10000,
      }],
      execution_settings: { general: { max_concurrent_tests: 2 } },
    },
    runtime_changes: [{
      id: 'evt-1',
      action: 'test.vusers.scale',
      label: 'VUsers changed',
      status: 'success',
      actor_display_name: 'Ops User',
      details: { group: 'buyers', target_vusers: 25 },
      created_at: '2026-06-07T14:05:00Z',
    }],
    archive: {
      test_manifest_file: 'test_manifest.json',
      transaction_count: 50,
      completed_at: '2026-06-07T14:10:00Z',
    },
    warnings: ['older archive warning'],
  }
}
