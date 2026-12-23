// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import GroupRuntimeSettingsDialog from './GroupRuntimeSettingsDialog'
import { findInRuntimeGroups, openRuntimeView, runtimeLabelVariants, runtimePanelButton } from './runtimeTabs/groupEditorTestNavigation'
import {
  changedRuntimeFieldKeys,
  effectiveRuntimeFieldValue,
} from './groupRuntimeSettingsModel'
import type { RuntimeOverrideFieldsExtension, RuntimeSettingsOverride } from '../types/runtimeSettings'
import { RUNTIME_PROTOCOL_OVERRIDE_SECTIONS } from './runtimeSettingsModel'
import { formatScriptProtocolLabel } from './scriptEditorRuntimeSettingsModel'
import { PROTOCOL_OVERRIDE_FIELD_SPECS, PROTOCOL_OVERRIDE_TAB_LABELS } from './runtime-settings/protocolOverrideFieldSpecs'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('changedRuntimeFieldKeys', () => {
  it('flags only fields whose effective value changed', () => {
    const before: RuntimeSettingsOverride = {
      pacing: { type: 'fixed_delay', delay_ms: 500 },
      think_time: { type: 'fixed', mean_ms: 100 },
    }
    const after: RuntimeSettingsOverride = {
      pacing: { type: 'fixed_delay', delay_ms: 2000 },
      think_time: { type: 'fixed', mean_ms: 100 },
    }
    expect(changedRuntimeFieldKeys(before, after)).toEqual(['pacing'])
  })

  it('resolves legacy aliases so a canonical section move is not a false change', () => {
    const before: RuntimeSettingsOverride = { log_level: 'debug' }
    const after: RuntimeSettingsOverride = { log: { level: 'debug' } }
    // Same effective log level; the log section itself appeared, which is a real
    // "log" change but must not flag log_level.
    const changed = changedRuntimeFieldKeys(before, after)
    expect(changed).not.toContain('log_level')
    expect(changed).toContain('log')
  })

  it('treats clearing an override as a change', () => {
    const before: RuntimeSettingsOverride = { base_url: 'https://a.example' }
    expect(changedRuntimeFieldKeys(before, {})).toEqual(['base_url'])
    expect(changedRuntimeFieldKeys(undefined, undefined)).toEqual([])
  })

  it('resolves iteration aliases with the section winning', () => {
    expect(effectiveRuntimeFieldValue({ iterations: 4 }, 'iterations')).toBe(4)
    expect(effectiveRuntimeFieldValue({ iterations: 4, run_logic: { iterations: 9 } }, 'iterations')).toBe(9)
    // A present section wins outright even when it leaves the aliased field
    // unset — execution ignores the legacy alias in that case.
    expect(effectiveRuntimeFieldValue({ iterations: 4, run_logic: { auto_transactions: 'tx' } }, 'iterations')).toBeUndefined()
    expect(effectiveRuntimeFieldValue({ log_level: 'debug', log: {} }, 'log_level')).toBeUndefined()
    expect(effectiveRuntimeFieldValue({ browser_config: { headless: true } }, 'browser')).toEqual({ headless: true })
  })
})

describe('GroupRuntimeSettingsDialog', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    vi.restoreAllMocks()
    container.remove()
  })

  function jsonResponse(body: unknown) {
    return new Response(JSON.stringify(body), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    })
  }

  function requestUrl(input: RequestInfo | URL) {
    if (typeof input === 'string') return input
    if (input instanceof URL) return input.toString()
    return input.url
  }

  async function flush(times = 5) {
    for (let i = 0; i < times; i++) {
      await act(async () => {
        await Promise.resolve()
      })
    }
  }

  it('renders inherited script Results and submits an explicit off/false/zero message detail while the result siblings stay inherited', async () => {
    const inherited = { message_detail: { mode: 'errors', include_resources: true, max_items: 128 }, property_analytics: [{ name: 'category', extraction: 'category', values: ['one'] }], csv_exports: [{ id: 'csv', file_name: 'detail.csv', action_name: 'Home', columns: [{ name: 'latency', metric: 'latency_ms' }] }] }
    let patchBody: { runtime_settings: RuntimeSettingsOverride & RuntimeOverrideFieldsExtension; fields: string[]; expected_revision: string } | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') { patchBody = JSON.parse(String(init.body)); return jsonResponse({}) }
      if (url.includes('/runtime-settings')) return jsonResponse({ test_id: 'results-run', group: 'HTTP', group_index: 0, protocol: 'http', status: 'QUEUED', editable: true, revision: 'sha256:results-observed', editable_fields: ['results'], script_settings: { results: inherited }, runtime_settings: {}, effective_settings: { results: inherited } })
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="results-run" groupName="HTTP" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    const errorTab = runtimePanelButton(dialog, 'Error handling')
    await act(async () => errorTab.click())
    const field = (name: string) => Array.from(dialog.querySelectorAll('label')).find(label => label.textContent?.includes(name))!
    const capture = field('Exchange capture').querySelector('select')!
    expect(capture.value).toBe('errors')
    await act(async () => { capture.value = 'off'; capture.dispatchEvent(new Event('change', { bubbles: true })) })
    const resources = field('Include fetched resources').querySelector('select')!
    await act(async () => { resources.value = 'false'; resources.dispatchEvent(new Event('change', { bubbles: true })) })
    const limit = field('Retained exchange limit').querySelector('input')!
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(limit, '0'); limit.dispatchEvent(new Event('input', { bubbles: true })); limit.dispatchEvent(new Event('change', { bubbles: true })) })
    const save = Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.includes('Save to run'))!
    await act(async () => save.click())
    await flush()
    expect(patchBody?.expected_revision).toBe('sha256:results-observed')
    expect(patchBody?.fields).toEqual(['results'])
    // Partial contract: only the edited path is listed and sent, so the
    // backend keeps csv_exports and property_analytics inherited from the script.
    expect(patchBody?.runtime_settings.results).toEqual({ message_detail: { mode: 'off', include_resources: false, max_items: 0 } })
    expect(patchBody?.runtime_settings.override_fields).toEqual(['results.message_detail'])
    expect(patchBody?.runtime_settings.results).not.toHaveProperty('csv_exports')
    expect(patchBody?.runtime_settings.results).not.toHaveProperty('property_analytics')
    expect(inherited.message_detail).toEqual({ mode: 'errors', include_resources: true, max_items: 128 })
  })

  it('offers no environment variable or redaction rule editor, since the run PATCH keeps them as stored', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) return jsonResponse({ test_id: 'env-run', group: 'HTTP', group_index: 0, protocol: 'http', status: 'QUEUED', editable: true, revision: 'sha256:env', editable_fields: ['results', 'base_url'], script_settings: {}, runtime_settings: {}, effective_settings: {} })
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="env-run" groupName="HTTP" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await act(async () => runtimePanelButton(dialog, 'Target & identity').click())
    expect(dialog.querySelector('[data-override-path="base_url"]')).not.toBeNull()
    expect(dialog.querySelector('[data-testid="scenario-env-overrides"]')).toBeNull()
    await act(async () => runtimePanelButton(dialog, 'Error Handling').click())
    expect(dialog.querySelector('[data-testid="scenario-protocol-mix-overrides"]')).not.toBeNull()
    expect(dialog.querySelector('[aria-label="Redaction rules"]')).toBeNull()
  })

  it.each(['zero replacement', 'explicit clear'])('submits WebSocket %s from the real group dialog without losing false or sibling settings', async operation => {
    const original = { callback_interval_ms: 500, read_timeout_ms: 100, compression: false, reconnect: false }
    let patchBody: { runtime_settings: RuntimeSettingsOverride; fields: string[] } | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') { patchBody = JSON.parse(String(init.body)); return jsonResponse({}) }
      if (url.includes('/runtime-settings')) return jsonResponse({ test_id: 'ws-run', group: 'WS', group_index: 0, protocol: 'websocket', status: 'QUEUED', editable: true, revision: 'sha256:ws-observed', editable_fields: ['websocket'], script_settings: { websocket: { callback_interval_ms: 0 } }, runtime_settings: { websocket: original }, effective_settings: { websocket: original } })
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="ws-run" groupName="WS" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    const callback = Array.from(dialog.querySelectorAll('label')).find(label => label.textContent?.includes('Callback dispatch interval (ms)'))!.querySelector('input')!
    expect(callback.placeholder).toBe('Inherit (0)')
    if (operation === 'explicit clear') {
      const clear = dialog.querySelector<HTMLButtonElement>('button[aria-label="Reset to inherited (WebSocket)"]')!
      expect(clear).not.toBeNull()
      await act(async () => clear.click())
    } else {
      const input = Array.from(dialog.querySelectorAll('label')).find(label => label.textContent?.includes('Callback dispatch interval (ms)'))!.querySelector('input')!
      expect(input.value).toBe('500')
      await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, '0'); input.dispatchEvent(new Event('input', { bubbles: true })); input.dispatchEvent(new Event('change', { bubbles: true })) })
      expect(input.validity.valid).toBe(true)
    }
    const save = Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.includes('Save to run'))!
    await act(async () => save.click())
    await flush()
    expect(patchBody?.fields).toEqual(['websocket'])
    expect(patchBody?.runtime_settings.websocket).toEqual(operation === 'explicit clear' ? undefined : { ...original, callback_interval_ms: 0 })
    expect(original.callback_interval_ms).toBe(500)
    expect(JSON.stringify(patchBody)).not.toContain('null')
  })

  it('names the field when a reset changes only override_fields (an explicit clear reset to inherited)', async () => {
    // The stored row lists log.level with no value (an explicit clear). Resetting it to
    // inherited leaves every section value unchanged, so only the override paths differ;
    // the PATCH must still name the field or the backend keeps the stored clear.
    let patchBody: { runtime_settings: RuntimeSettingsOverride & RuntimeOverrideFieldsExtension; fields: string[] } | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') { patchBody = JSON.parse(String(init.body)); return jsonResponse({}) }
      if (url.includes('/runtime-settings')) return jsonResponse({ test_id: 'clear-run', group: 'HTTP', group_index: 0, protocol: 'http', status: 'QUEUED', editable: true, revision: 'sha256:clear', editable_fields: ['log', 'log_level'], script_settings: { log: { level: 'extended' } }, runtime_settings: { override_fields: ['log.level'] }, effective_settings: {} })
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="clear-run" groupName="HTTP" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    const clear = dialog.querySelector('button[aria-label="Reset to inherited (VUser log level)"]') as HTMLButtonElement
    expect(clear).not.toBeNull()
    await act(async () => clear.click())
    const save = Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.includes('Save to run'))!
    await act(async () => save.click())
    await flush()
    expect(dialog.textContent).not.toContain('No changes to save.')
    expect(patchBody?.fields).toEqual(expect.arrayContaining(['log_level', 'log']))
    expect(patchBody?.runtime_settings.override_fields ?? []).not.toContain('log.level')
  })

  it('shows a stored Kafka override and saves a Kafka edit as the kafka field', async () => {
    let patchBody: { runtime_settings: RuntimeSettingsOverride & RuntimeOverrideFieldsExtension; fields: string[] } | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') { patchBody = JSON.parse(String(init.body)); return jsonResponse({}) }
      if (url.includes('/runtime-settings')) return jsonResponse({ test_id: 'kafka-run', group: 'Orders', group_index: 0, protocol: 'kafka', status: 'QUEUED', editable: true, revision: 'sha256:kafka', editable_fields: ['kafka'], runtime_settings: { kafka: { client_id: 'orders' }, override_fields: ['kafka.client_id'] }, effective_settings: {} })
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="kafka-run" groupName="Orders" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    // Inside the Kafka sub-section the protocol name is not repeated.
    const input = findInRuntimeGroups(dialog, () => Array.from(dialog.querySelectorAll('label')).find(label => label.querySelector('span')?.textContent === 'Client ID')?.querySelector('input'))
    expect(input?.value).toBe('orders')
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'changed'); input!.dispatchEvent(new Event('input', { bubbles: true })) })
    await act(async () => Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.includes('Save to run'))!.click())
    await flush()
    expect(dialog.textContent).not.toContain('No changes to save.')
    expect(patchBody?.fields).toEqual(['kafka'])
    expect(patchBody?.runtime_settings.kafka).toEqual({ client_id: 'changed' })
  })

  type PatchBody = { runtime_settings: RuntimeSettingsOverride & RuntimeOverrideFieldsExtension; fields: string[] }

  function mockGroupView(view: Record<string, unknown>, onPatch: (body: PatchBody) => void) {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') { onPatch(JSON.parse(String(init.body))); return jsonResponse({}) }
      if (url.includes('/runtime-settings')) return jsonResponse({ group_index: 0, revision: 'sha256:view', effective_settings: {}, ...view })
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
  }

  async function openTab(dialog: HTMLElement, label: string) {
    const tab = runtimePanelButton(dialog, label)
    await act(async () => tab.click())
    await flush()
  }

  /** An input by its label, in the canonical group that shows it. */
  function labeledInput(dialog: HTMLElement, label: string): HTMLInputElement | undefined {
    const names = runtimeLabelVariants(label)
    // A number label carries its unit ("… (ms)").
    const named = (text: string) => names.some(name => text === name || text.startsWith(`${name} (`))
    return findInRuntimeGroups(dialog, () => Array.from(dialog.querySelectorAll('label')).find(candidate => named(candidate.querySelector('span')?.textContent ?? ''))?.querySelector('input')) ?? undefined
  }

  async function typeInto(input: HTMLInputElement, value: string) {
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value); input.dispatchEvent(new Event('input', { bubbles: true })) })
  }

  async function clickSave(dialog: HTMLElement) {
    await act(async () => Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.includes('Save to run'))!.click())
    await flush()
  }

  // The first plain text field of a section, else its first number field
  // (one every group of the protocol shows: not provider- or mode-specific).
  const firstTypableSpec = (section: (typeof RUNTIME_PROTOCOL_OVERRIDE_SECTIONS)[number]) => {
    const specs = PROTOCOL_OVERRIDE_FIELD_SPECS[section].filter(spec => !spec.unsupported && !spec.shownWhen)
    return specs.find(spec => spec.kind === 'text') ?? specs.find(spec => spec.kind === 'number')!
  }

  it.each(RUNTIME_PROTOCOL_OVERRIDE_SECTIONS.map(section => [section]))('saves an edit on the %s tab as that section field', async section => {
    const spec = firstTypableSpec(section)
    let patchBody: PatchBody | undefined
    mockGroupView({ test_id: `${section}-run`, group: 'G', protocol: section, status: 'QUEUED', editable: true, runtime_settings: {} }, body => { patchBody = body })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId={`${section}-run`} groupName="G" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await openTab(dialog, PROTOCOL_OVERRIDE_TAB_LABELS[section])
    // A number label carries its unit ("… (ms)").
    const input = labeledInput(dialog, spec.label) ?? Array.from(dialog.querySelectorAll('label')).find(candidate => candidate.querySelector('span')?.textContent?.startsWith(`${spec.label} (`))?.querySelector('input') ?? undefined
    expect(input, spec.label).toBeTruthy()
    await typeInto(input!, spec.kind === 'number' ? '7' : 'edited-value')
    await clickSave(dialog)
    expect(dialog.textContent).not.toContain('No changes to save.')
    expect(patchBody?.fields).toEqual([section])
    expect(patchBody?.runtime_settings.override_fields).toContain(spec.path)
  })

  it('offers the LLM quota override for a queued run whose script actions are not in the view', async () => {
    mockGroupView({ test_id: 'llm-run', group: 'G', protocol: 'http', status: 'QUEUED', editable: true, runtime_settings: {} }, () => {})
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="llm-run" groupName="G" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await openTab(dialog, 'Iteration pacing')
    expect(dialog.querySelector('[data-testid="pacing-quota-editor"]')).not.toBeNull()
  })

  it('offers no environment variable or redaction rule editor, which the run PATCH refuses', async () => {
    mockGroupView({ test_id: 'env-run', group: 'G', protocol: 'http', status: 'QUEUED', editable: true, runtime_settings: {} }, () => {})
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="env-run" groupName="G" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await openTab(dialog, 'Target & identity')
    expect(dialog.querySelector('[data-override-path="base_url"]')).not.toBeNull()
    expect(dialog.querySelector('[data-override-path="env"]')).toBeNull()
    await openTab(dialog, 'Error Handling')
    expect(dialog.querySelector('[data-testid="redaction-rules-editor"]')).toBeNull()
  })

  it('saves a group whose row lists environment variables without sending env or its paths', async () => {
    let patchBody: PatchBody | undefined
    mockGroupView({
      test_id: 'env-row-run', group: 'G', protocol: 'http', status: 'QUEUED', editable: true,
      runtime_settings: { override_fields: ['env.REGION', 'redaction_rules', 'pacing.type', 'pacing.delay_ms'], env: { REGION: 'west' }, redaction_rules: [{ name: 'card', pattern: '\\d{16}' }], pacing: { type: 'fixed_delay', delay_ms: 500 } },
    }, body => { patchBody = body })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="env-row-run" groupName="G" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await act(async () => (dialog.querySelector('button[aria-label="Reset to inherited (Pacing)"]') as HTMLButtonElement).click())
    await clickSave(dialog)
    expect(patchBody?.fields).toEqual(['pacing'])
    expect(patchBody?.runtime_settings.env).toBeUndefined()
    expect(patchBody?.runtime_settings.redaction_rules).toBeUndefined()
    expect((patchBody?.runtime_settings.override_fields ?? []).filter(path => path.startsWith('env') || path === 'redaction_rules')).toEqual([])
  })

  it('names both pacing and kafka when a save edits both', async () => {
    let patchBody: PatchBody | undefined
    mockGroupView({ test_id: 'mixed-run', group: 'Orders', protocol: 'kafka', status: 'QUEUED', editable: true, runtime_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 } } }, body => { patchBody = body })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="mixed-run" groupName="Orders" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await act(async () => (dialog.querySelector('button[aria-label="Reset to inherited (Pacing)"]') as HTMLButtonElement).click())
    await openTab(dialog, 'Kafka')
    await typeInto(labeledInput(dialog, 'Client ID')!, 'orders-client')
    await clickSave(dialog)
    expect(patchBody?.fields).toEqual(['pacing', 'kafka'])
    expect(patchBody?.runtime_settings.kafka).toEqual({ client_id: 'orders-client' })
  })

  it('names kafka when a save only resets a stored kafka override', async () => {
    let patchBody: PatchBody | undefined
    mockGroupView({ test_id: 'reset-run', group: 'Orders', protocol: 'kafka', status: 'QUEUED', editable: true, runtime_settings: { kafka: { client_id: 'orders' }, override_fields: ['kafka.client_id'] } }, body => { patchBody = body })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="reset-run" groupName="Orders" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await openTab(dialog, 'Kafka')
    const reset = findInRuntimeGroups(dialog, () => Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(button => /reset|clear/i.test(button.getAttribute('aria-label') || '') && /Client ID/.test(button.getAttribute('aria-label') || '')))
    expect(reset).toBeTruthy()
    await act(async () => reset!.click())
    await clickSave(dialog)
    expect(patchBody?.fields).toEqual(['kafka'])
    expect(patchBody?.runtime_settings.override_fields ?? []).not.toContain('kafka.client_id')
  })

  it('reports a change the server does not accept from the run view instead of dropping it', async () => {
    let patched = false
    mockGroupView({ test_id: 'narrow-run', group: 'Orders', protocol: 'kafka', status: 'QUEUED', editable: true, editable_fields: ['pacing'], runtime_settings: {} }, () => { patched = true })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="narrow-run" groupName="Orders" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await openTab(dialog, 'Kafka')
    await typeInto(labeledInput(dialog, 'Client ID')!, 'orders-client')
    await clickSave(dialog)
    expect(patched).toBe(false)
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('Kafka')
  })

  it('shows the script SOAP section as inherited and adds a namespace to the inherited map', async () => {
    let patchBody: PatchBody | undefined
    const scriptSoap = { version: '1.2', fault_handling: { fail_on_fault: true }, namespaces: { soapenv: 'http://www.w3.org/2003/05/soap-envelope', ord: 'urn:orders' } }
    mockGroupView({ test_id: 'soap-script-run', group: 'SOAP', protocol: 'soap', status: 'QUEUED', editable: true, script_settings: { soap: scriptSoap }, runtime_settings: {} }, body => { patchBody = body })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="soap-script-run" groupName="SOAP" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await openTab(dialog, 'SOAP')
    const version = dialog.querySelector('select[aria-label="SOAP version"]') as HTMLSelectElement
    expect(version.options[0].textContent).toBe('Inherit (SOAP 1.2)')
    expect(dialog.textContent).toContain('Inherit (Enabled)')
    expect(dialog.querySelectorAll('[aria-label^="Namespace "][aria-label$=" prefix"]').length).toBe(2)
    await typeInto(dialog.querySelector('input[aria-label="New namespace prefix"]') as HTMLInputElement, 'cust')
    await typeInto(dialog.querySelector('input[aria-label="New namespace URI"]') as HTMLInputElement, 'urn:customers')
    await act(async () => Array.from(dialog.querySelectorAll('button')).find(button => button.textContent === 'Add namespace')!.click())
    await clickSave(dialog)
    expect(patchBody?.fields).toEqual(['soap'])
    expect(patchBody?.runtime_settings.soap?.namespaces).toEqual({ ...scriptSoap.namespaces, cust: 'urn:customers' })
    expect(patchBody?.runtime_settings.override_fields).toEqual(['soap.namespaces'])
  })

  it('shows script native protocol values as inherited and reports no changes on an untouched save', async () => {
    let patched = false
    mockGroupView({ test_id: 'kafka-script-run', group: 'Orders', protocol: 'kafka', status: 'QUEUED', editable: true, script_settings: { kafka: { topic: 'orders', client_id: 'script-client' } }, runtime_settings: {} }, () => { patched = true })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="kafka-script-run" groupName="Orders" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await openTab(dialog, 'Kafka')
    const topic = labeledInput(dialog, 'Default Kafka topic')!
    const clientId = labeledInput(dialog, 'Client ID')!
    expect([topic.value || topic.placeholder, clientId.value || clientId.placeholder]).toEqual(['Inherit (orders)', 'Inherit (script-client)'])
    await clickSave(dialog)
    expect(patched).toBe(false)
    expect(dialog.textContent).toContain('No changes to save.')
  })

  it('lists the SOAP and native protocol rows in the read-only summary of a started run', async () => {
    mockGroupView({
      test_id: 'running-kafka', group: 'Orders', protocol: 'kafka', status: 'RUNNING', editable: false, editable_reason: 'run is RUNNING',
      runtime_settings: { kafka: { topic: 'group-topic' } },
      effective_settings: { kafka: { topic: 'group-topic' }, soap: { version: '1.2' } },
    }, () => {})
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="running-kafka" groupName="Orders" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const rows = Array.from(document.querySelectorAll('.group-run-settings-summary tbody tr')).map(row => Array.from(row.querySelectorAll('td')).map(cell => cell.textContent))
    expect(rows).toContainEqual(['Kafka', 'Default Kafka topic: group-topic', 'Group override'])
    expect(rows.find(row => row[0] === 'SOAP')?.[1]).toBe('SOAP protocol version: SOAP 1.2')
    expect(rows.some(row => row[0] === 'JMS')).toBe(false)
    // A read-only view has nothing to cancel: its footer button closes it.
    const footerButtons = Array.from(document.querySelectorAll('.group-run-settings-footer button')).map(button => button.textContent?.trim())
    expect(footerButtons).toContain('Close')
    expect(footerButtons).not.toContain('Cancel')
  })

  it('names protocol fields and hides their credentials in the read-only summary', async () => {
    mockGroupView({
      test_id: 'running-kafka-creds', group: 'Orders', protocol: 'kafka', status: 'RUNNING', editable: false, editable_reason: 'run is RUNNING',
      runtime_settings: { kafka: { sasl_username: 'svc', sasl_password: 'hunter2', brokers: ['b1:9092', 'b2:9092'] }, override_fields: ['kafka.sasl_password'] },
      effective_settings: { kafka: { sasl_username: 'svc', sasl_password: 'hunter2', brokers: ['b1:9092', 'b2:9092'] } },
    }, () => {})
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="running-kafka-creds" groupName="Orders" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const kafka = Array.from(document.querySelectorAll('.group-run-settings-summary tbody tr')).find(row => row.querySelector('td')?.textContent === 'Kafka')
    expect(kafka?.textContent).toContain('b1:9092, b2:9092')
    expect(kafka?.textContent).not.toContain('hunter2')
    expect(kafka?.querySelector('.group-run-settings-source')?.textContent).toBe('Group override (some fields)')
  })

  it('says the compiled settings are unavailable instead of a table of dashes', async () => {
    mockGroupView({
      test_id: 'finished-run', group: 'Orders', protocol: 'http', status: 'COMPLETE', editable: false, editable_reason: 'run is COMPLETE',
      runtime_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 } },
      effective_settings: undefined,
    }, () => {})
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="finished-run" groupName="Orders" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    expect(document.querySelector('[data-testid="group-run-settings-unavailable"]')?.textContent).toContain('no longer available')
    expect(document.querySelector('.group-run-settings-summary')).toBeNull()
    expect(document.querySelector('.group-run-settings-dialog')?.textContent).not.toContain('Settings shown as configured for this run.')
  })

  it('keeps an untouched SOAP section and its masked password out of a sibling reset', async () => {
    let patchBody: { runtime_settings: RuntimeSettingsOverride & RuntimeOverrideFieldsExtension; fields: string[] } | undefined
    const soap = { version: '1.2', ws_security: { username_token: { username: 'svc', password: '[REDACTED]' } } }
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') { patchBody = JSON.parse(String(init.body)); return jsonResponse({}) }
      if (url.includes('/runtime-settings')) return jsonResponse({ test_id: 'soap-run', group: 'SOAP', group_index: 0, protocol: 'soap', status: 'QUEUED', editable: true, revision: 'sha256:soap', editable_fields: ['pacing', 'soap'], runtime_settings: { soap, pacing: { type: 'fixed_delay', delay_ms: 500 } }, effective_settings: {} })
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId="soap-run" groupName="SOAP" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    await act(async () => (dialog.querySelector('button[aria-label="Reset to inherited (Pacing)"]') as HTMLButtonElement).click())
    await act(async () => Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.includes('Save to run'))!.click())
    await flush()
    expect(patchBody?.fields).toEqual(['pacing'])
    // The section rides along unchanged (masked sentinel preserved) and stays listed.
    expect(patchBody?.runtime_settings.soap).toEqual(soap)
    expect(patchBody?.runtime_settings.override_fields).toContain('soap')
  })

  function tabByLabel(dialog: HTMLElement, label: string) {
    return runtimePanelButton(dialog, label)
  }

  function labelledControl<T extends HTMLElement>(dialog: HTMLElement, labelText: string, selector: string): T {
    const names = runtimeLabelVariants(labelText)
    const label = findInRuntimeGroups(dialog, () => Array.from(dialog.querySelectorAll('label')).find(candidate =>
      Array.from(candidate.querySelectorAll(':scope > span')).some(span => names.includes((span.textContent || '').trim())),
    ))
    const found = label?.querySelector(selector) as T | null
    if (!found) throw new Error(`control not found for label: ${labelText}`)
    return found
  }

  async function mountQueuedProtocolRun(protocol: string, runtimeSettings: RuntimeSettingsOverride & RuntimeOverrideFieldsExtension, scriptSettings: Record<string, unknown> = {}) {
    const sent: { body?: { runtime_settings: RuntimeSettingsOverride & RuntimeOverrideFieldsExtension; fields: string[] } } = {}
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') { sent.body = JSON.parse(String(init.body)); return jsonResponse({}) }
      if (url.includes('/runtime-settings')) return jsonResponse({ test_id: `${protocol}-run`, group: 'Stream', group_index: 0, protocol, status: 'QUEUED', editable: true, revision: `sha256:${protocol}`, editable_fields: ['pacing', protocol], script_settings: scriptSettings, runtime_settings: runtimeSettings, effective_settings: {} })
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId={`${protocol}-run`} groupName="Stream" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    return { dialog: document.querySelector('.group-run-settings-dialog') as HTMLElement, sent }
  }

  async function saveToRun(dialog: HTMLElement) {
    await act(async () => Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.includes('Save to run'))!.click())
    await flush()
  }

  it('saves a Kafka leaf edit under the kafka field and keeps the masked SASL password', async () => {
    const { dialog, sent } = await mountQueuedProtocolRun('kafka', { kafka: { sasl_password: '[REDACTED]', topic: 'payments' }, override_fields: ['kafka.sasl_password', 'kafka.topic'] }, { kafka: { topic: 'orders' } })
    await act(async () => tabByLabel(dialog, 'Kafka').click())
    const topic = labelledControl<HTMLInputElement>(dialog, 'Default Kafka topic', 'input')
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(topic, 'refunds'); topic.dispatchEvent(new Event('input', { bubbles: true })) })
    await saveToRun(dialog)
    expect(dialog.textContent).not.toContain('No changes to save.')
    expect(sent.body?.fields).toEqual(['kafka'])
    expect(sent.body?.runtime_settings.kafka).toEqual({ sasl_password: '[REDACTED]', topic: 'refunds' })
    expect(sent.body?.runtime_settings.override_fields).toEqual(expect.arrayContaining(['kafka.sasl_password', 'kafka.topic']))
  })

  it('keeps untouched v1 Kafka and gRPC sections out of a sibling reset', async () => {
    const kafka = { topic: 'v1-topic', sasl_password: '[REDACTED]' }
    const grpc = { metadata: { authorization: '[REDACTED]', 'x-trace': '1' } }
    const { dialog, sent } = await mountQueuedProtocolRun('kafka', { pacing: { type: 'fixed_delay', delay_ms: 500 }, kafka, grpc } as RuntimeSettingsOverride & RuntimeOverrideFieldsExtension)
    await act(async () => (dialog.querySelector('button[aria-label="Reset to inherited (Pacing)"]') as HTMLButtonElement).click())
    await saveToRun(dialog)
    expect(sent.body?.fields).toEqual(['pacing'])
    expect(sent.body?.runtime_settings.kafka).toEqual(kafka)
    expect(sent.body?.runtime_settings.grpc).toEqual(grpc)
  })

  it('saves an edit inside a SOAP section that holds a masked password, sending the mask back', async () => {
    const { dialog, sent } = await mountQueuedProtocolRun('soap', { soap: { version: '1.2', ws_security: { username_token: { username: 'svc', password: '[REDACTED]' } } } })
    await act(async () => tabByLabel(dialog, 'SOAP').click())
    const version = labelledControl<HTMLSelectElement>(dialog, 'SOAP version', 'select')
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(version, '1.1'); version.dispatchEvent(new Event('change', { bubbles: true })) })
    await saveToRun(dialog)
    expect(sent.body?.fields).toEqual(['soap'])
    expect(sent.body?.runtime_settings.soap?.version).toBe('1.1')
    expect(sent.body?.runtime_settings.soap?.ws_security?.username_token).toEqual({ username: 'svc', password: '[REDACTED]' })
  })

  it.each([
    ['kafka', { kafka: { topic: 'orders', sasl_password: '[REDACTED]' }, pacing: { type: 'fixed_delay', delay_ms: 500 } }],
    ['soap', { soap: { version: '1.2', ws_security: { username_token: { username: 'svc', password: '[REDACTED]' } } }, pacing: { type: 'fixed_delay', delay_ms: 500 } }],
  ])('shows the read-only summary for a started %s group without its protocol credentials', async (protocol, runtimeSettings) => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({ test_id: `${protocol}-started`, group: 'Stream', group_index: 0, protocol, status: 'RUNNING', editable: false, revision: 'sha256:started', editable_reason: 'run is RUNNING', editable_fields: [], runtime_settings: runtimeSettings, effective_settings: runtimeSettings })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => root.render(<GroupRuntimeSettingsDialog testId={`${protocol}-started`} groupName="Stream" onClose={() => {}} onSaved={() => {}} />))
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    expect(dialog.textContent).toContain('Read-only')
    expect(dialog.textContent).toContain(`${formatScriptProtocolLabel(protocol)} · `)
    expect(dialog.querySelector('.runtime-override-tabs')).toBeNull()
    const pacing = Array.from(dialog.querySelectorAll('.group-run-settings-summary-row')).find(row => row.querySelector('td')?.textContent === 'Pacing')
    expect(pacing?.textContent).toContain('Group override')
    expect(dialog.textContent).not.toContain('[REDACTED]')
    expect(dialog.textContent).not.toContain('svc')
  })

  it('renders the editable group editor for a queued run and skips saving when nothing changed', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'queued-1',
          group: 'Buyers',
          group_index: 0,
          script_name: 'Checkout',
          protocol: 'http',
          status: 'QUEUED',
          editable: true,
          revision: 'sha256:runtime-v1',
          editable_fields: ['pacing', 'think_time', 'java_vuser'],
          runtime_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 } },
          test_runtime_settings: { think_time: { type: 'fixed', mean_ms: 250 } },
          effective_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 } },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    const onSaved = vi.fn()
    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="queued-1" groupName="Buyers" onClose={() => {}} onSaved={onSaved} />,
      )
    })
    await flush()

    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    expect(dialog.textContent).toContain('Runtime settings · Buyers')
    expect(dialog.textContent).not.toContain('Read-only')
    // The per-group runtime editor is mounted in editable mode with the
    // single-target framing: no cross-group apply affordance, no focus picker.
    expect(dialog.querySelector('[data-testid="runtime-settings-canonical-groups"]')).not.toBeNull()
    expect(dialog.textContent).toContain('Run overrides')
    // The test row below the group reads as the run's default, the group row as its own.
    const summarySource = (label: string) => Array.from(dialog.querySelectorAll('.runtime-override-summary tr'))
      .find(row => row.querySelector('td')?.textContent === label)?.querySelector('.runtime-source-badge')?.textContent
    expect(summarySource('Think time')).toBe('Run default')
    expect(summarySource('Pacing')).toBe('Group override')
    expect(dialog.textContent).not.toContain('Scenario default')
    // No Apply to groups affordance (the WebSocket callback-interval row
    // reuses the apply row's layout class, so look for the action itself).
    expect(Array.from(dialog.querySelectorAll('button')).some(button => button.textContent?.includes('Apply to groups'))).toBe(false)
    expect(dialog.querySelector('.runtime-apply-panel')).toBeNull()
    expect(dialog.querySelector('select[aria-label="Script group"]')).toBeNull()

    const saveButton = Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.includes('Save to run')) as HTMLButtonElement
    expect(saveButton).toBeDefined()
    const callsBeforeSave = fetchMock.mock.calls.length
    await act(async () => {
      saveButton.click()
    })
    await flush()

    // No field changed: the dialog reports it and never issues the PATCH.
    expect(dialog.textContent).toContain('No changes to save.')
    expect(fetchMock.mock.calls.length).toBe(callsBeforeSave)
    expect(onSaved).not.toHaveBeenCalled()

    // The view carries no script_id, so no script fetch happens and the
    // imported-source panel is absent.
    expect(dialog.querySelector('.group-run-settings-imported')).toBeNull()
    expect(fetchMock.mock.calls.some(([input]) => String(input).includes('/scripts/'))).toBe(false)
  })

  it('does not flag phantom changes from draft materialization on an untouched save', async () => {
    // A partial error-handling section (only max_retries) materializes explicit
    // continue_on_error/snapshot_on_error=false in the draft; the baseline must
    // round-trip through the same transform so an untouched save stays a no-op.
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'queued-2',
          group: 'Buyers',
          group_index: 0,
          protocol: 'http',
          status: 'QUEUED',
          editable: true,
          revision: 'sha256:runtime-v1',
          editable_fields: ['error_handling', 'iterations'],
          runtime_settings: { error_handling: { max_retries: 3 }, iterations: 4, run_logic: { auto_transactions: 'tx' } },
          effective_settings: { error_handling: { max_retries: 3 } },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    const onSaved = vi.fn()
    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="queued-2" groupName="Buyers" onClose={() => {}} onSaved={onSaved} />,
      )
    })
    await flush()

    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    const saveButton = Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.includes('Save to run')) as HTMLButtonElement
    const callsBeforeSave = fetchMock.mock.calls.length
    await act(async () => {
      saveButton.click()
    })
    await flush()

    expect(dialog.textContent).toContain('No changes to save.')
    expect(fetchMock.mock.calls.length).toBe(callsBeforeSave)
    expect(onSaved).not.toHaveBeenCalled()
  })

  it('keeps the draft and error visible when a save is rejected', async () => {
    let patchCount = 0
    let patchBody: Record<string, unknown> | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') {
        patchCount++
        patchBody = JSON.parse(String(init.body))
        return new Response(JSON.stringify({ error: 'runtime settings blocked: open workload requires TPS pacing' }), {
          status: 400,
          headers: { 'Content-Type': 'application/json' },
        })
      }
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'queued-3',
          group: 'Buyers',
          group_index: 0,
          protocol: 'http',
          status: 'QUEUED',
          editable: true,
          revision: 'sha256:runtime-v1',
          editable_fields: ['pacing'],
          runtime_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 } },
          effective_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 } },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="queued-3" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />,
      )
    })
    await flush()

    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    // Edit pacing through the editor's Iteration Pacing tab so the draft dirties.
    const pacingTab = runtimePanelButton(dialog, 'Iteration pacing')
    await act(async () => {
      pacingTab.click()
    })
    const delayInput = Array.from(dialog.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Post-iteration delay (ms)'))
      ?.querySelector('input') as HTMLInputElement | undefined
    expect(delayInput).toBeDefined()
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(delayInput, '9')
      delayInput?.dispatchEvent(new Event('input', { bubbles: true }))
      delayInput?.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const saveButton = Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.includes('Save to run')) as HTMLButtonElement
    await act(async () => {
      saveButton.click()
    })
    await flush()

    expect(patchCount).toBe(1)
    expect(patchBody?.expected_revision).toBe('sha256:runtime-v1')
    // The rejection is shown, the editor stays mounted, and the edited value survives.
    expect(dialog.textContent).toContain('runtime settings blocked')
    expect(dialog.querySelector('[data-testid="runtime-settings-canonical-groups"]')).not.toBeNull()
    const survivingInput = Array.from(dialog.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Post-iteration delay (ms)'))
      ?.querySelector('input') as HTMLInputElement | undefined
    expect(survivingInput?.value).toBe('9')
  })

  it('turns a newer post-error refresh revision into an explicit conflict', async () => {
    let getCount = 0
    const patchBodies: Array<{ expected_revision?: string }> = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') {
        patchBodies.push(JSON.parse(String(init.body)))
        return new Response(JSON.stringify({ error: 'runtime settings blocked: revise pacing' }), {
          status: 400,
          headers: { 'Content-Type': 'application/json' },
        })
      }
      if (url.includes('/runtime-settings')) {
        getCount++
        return jsonResponse({
          test_id: 'queued-refresh-conflict',
          group: 'Buyers',
          group_index: 0,
          protocol: 'http',
          status: 'QUEUED',
          editable: true,
          revision: getCount === 1 ? 'sha256:runtime-old' : 'sha256:runtime-new',
          editable_fields: ['pacing'],
          runtime_settings: { pacing: { type: 'fixed_delay', delay_ms: getCount === 1 ? 500 : 700 } },
          effective_settings: { pacing: { type: 'fixed_delay', delay_ms: getCount === 1 ? 500 : 700 } },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="queued-refresh-conflict" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />,
      )
    })
    await flush()

    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    const pacingTab = runtimePanelButton(dialog, 'Iteration pacing')
    await act(async () => {
      pacingTab.click()
    })
    const delayInput = Array.from(dialog.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Post-iteration delay (ms)'))
      ?.querySelector('input') as HTMLInputElement
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(delayInput, '9')
      delayInput.dispatchEvent(new Event('input', { bubbles: true }))
      delayInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const saveButton = Array.from(dialog.querySelectorAll('button'))
      .find(button => button.textContent?.includes('Save to run')) as HTMLButtonElement
    await act(async () => {
      saveButton.click()
    })
    await flush()

    expect(patchBodies).toEqual([expect.objectContaining({ expected_revision: 'sha256:runtime-old' })])
    expect(getCount).toBe(2)
    expect(dialog.textContent).toContain('Runtime settings changed in another session')
    expect(saveButton.disabled).toBe(true)
    const survivingInput = Array.from(dialog.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Post-iteration delay (ms)'))
      ?.querySelector('input') as HTMLInputElement
    expect(survivingInput.value).toBe('9')
  })

  it('sends the shared revision and requires an explicit reload after a 409', async () => {
    let getCount = 0
    const patchBodies: Array<{ expected_revision?: string }> = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') {
        patchBodies.push(JSON.parse(String(init.body)))
        return new Response(JSON.stringify({ error: 'group settings changed since they were loaded' }), {
          status: 409,
          headers: { 'Content-Type': 'application/json' },
        })
      }
      if (url.includes('/runtime-settings')) {
        getCount++
        return jsonResponse({
          test_id: 'queued-conflict',
          group: 'Buyers',
          group_index: 0,
          protocol: 'http',
          status: 'QUEUED',
          editable: true,
          revision: getCount === 1 ? 'sha256:stale' : 'sha256:fresh',
          editable_fields: ['pacing'],
          runtime_settings: { pacing: { type: 'fixed_delay', delay_ms: getCount === 1 ? 500 : 700 } },
          effective_settings: { pacing: { type: 'fixed_delay', delay_ms: getCount === 1 ? 500 : 700 } },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="queued-conflict" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />,
      )
    })
    await flush()

    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    const pacingTab = runtimePanelButton(dialog, 'Iteration pacing')
    await act(async () => {
      pacingTab.click()
    })
    const delayInput = Array.from(dialog.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Post-iteration delay (ms)'))
      ?.querySelector('input') as HTMLInputElement
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(delayInput, '9')
      delayInput.dispatchEvent(new Event('input', { bubbles: true }))
      delayInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const saveButton = Array.from(dialog.querySelectorAll('button'))
      .find(button => button.textContent?.includes('Save to run')) as HTMLButtonElement
    await act(async () => {
      saveButton.click()
    })
    await flush()

    expect(patchBodies[0]?.expected_revision).toBe('sha256:stale')
    expect(getCount).toBe(1)
    expect(dialog.textContent).toContain('Runtime settings changed in another session')
    expect(saveButton.disabled).toBe(true)

    const reloadButton = Array.from(dialog.querySelectorAll('button'))
      .find(button => button.textContent?.includes('Reload settings')) as HTMLButtonElement
    await act(async () => {
      reloadButton.click()
    })
    await flush()
    expect(getCount).toBe(2)
    expect(dialog.textContent).not.toContain('Runtime settings changed in another session')
    // The edit survives the reload, carried onto the newer row, and saves against its revision.
    await act(async () => {
      runtimePanelButton(dialog, 'Iteration pacing').click()
    })
    const reloadedInput = Array.from(dialog.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Post-iteration delay (ms)'))
      ?.querySelector('input') as HTMLInputElement
    expect(reloadedInput.value).toBe('9')
    expect(dialog.querySelector('.group-run-settings-status')?.textContent).toContain('kept your edits')
    expect(saveButton.disabled).toBe(false)
    await act(async () => {
      saveButton.click()
    })
    await flush()
    expect(patchBodies[1]?.expected_revision).toBe('sha256:fresh')
  })

  it('asks before Escape, Close or Cancel drop an unsaved edit, and closes an untouched dialog at once', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'queued-guard', group: 'Buyers', group_index: 0, protocol: 'http', status: 'QUEUED', editable: true,
          revision: 'sha256:guard', editable_fields: ['pacing'],
          runtime_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 } },
          effective_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 } },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    const onClose = vi.fn()
    await act(async () => {
      root.render(<GroupRuntimeSettingsDialog testId="queued-guard" groupName="Buyers" onClose={onClose} onSaved={() => {}} />)
    })
    await flush()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    const pressEscape = async () => {
      await act(async () => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })) })
      await flush()
    }
    await pressEscape()
    expect(confirm).not.toHaveBeenCalled()
    expect(onClose).toHaveBeenCalledTimes(1)

    await act(async () => { runtimePanelButton(dialog, 'Iteration pacing').click() })
    const delayInput = Array.from(dialog.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Post-iteration delay (ms)'))
      ?.querySelector('input') as HTMLInputElement
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(delayInput, '9')
      delayInput.dispatchEvent(new Event('input', { bubbles: true }))
      delayInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await pressEscape()
    for (const label of ['Close', 'Cancel']) {
      await act(async () => { (Array.from(dialog.querySelectorAll('button')).find(button => button.textContent?.trim() === label) as HTMLButtonElement).click() })
      await flush()
    }
    expect(confirm).toHaveBeenCalledTimes(3)
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(delayInput.value).toBe('9')
    confirm.mockReturnValue(true)
    await pressEscape()
    expect(onClose).toHaveBeenCalledTimes(2)
  })

  it('prints nested HTTP values of a started run as labelled fields, never as JSON', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        const http = { request_timeout_ms: 5000, tls: { insecure_skip_verify: true, min_version: '1.2' }, auth: { type: 'basic', username: 'svc', password: '{{secret.API_PASSWORD}}' } }
        return jsonResponse({
          test_id: 'running-http', group: 'Buyers', group_index: 0, protocol: 'http', status: 'RUNNING', editable: false,
          revision: 'sha256:nested', editable_reason: 'run is RUNNING', editable_fields: [],
          runtime_settings: { http }, effective_settings: { http },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => {
      root.render(<GroupRuntimeSettingsDialog testId="running-http" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />)
    })
    await flush()
    const rows = Array.from(document.querySelectorAll('.group-run-settings-summary-row'))
    const httpRow = rows.find(row => row.querySelector('td')?.textContent === 'HTTP transport')
    const value = httpRow?.querySelector('.group-run-settings-value')?.textContent ?? ''
    expect(value).not.toBe('')
    expect(value).not.toContain('{"')
    expect(value).not.toContain('[object Object]')
  })

  it('reports a run that started during the edit instead of a revision conflict', async () => {
    let getCount = 0
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') {
        return new Response(JSON.stringify({ error: 'test is RUNNING; group settings are editable only before the run starts', code: 'not_editable' }), {
          status: 409,
          headers: { 'Content-Type': 'application/json' },
        })
      }
      if (url.includes('/runtime-settings')) {
        getCount++
        return jsonResponse({
          test_id: 'started-during-edit',
          group: 'Buyers',
          group_index: 0,
          protocol: 'http',
          status: getCount === 1 ? 'QUEUED' : 'RUNNING',
          editable: getCount === 1,
          revision: 'sha256:same',
          editable_fields: ['pacing'],
          runtime_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 } },
          effective_settings: { pacing: { type: 'fixed_delay', delay_ms: 500 } },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="started-during-edit" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />,
      )
    })
    await flush()

    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    const pacingTab = runtimePanelButton(dialog, 'Iteration pacing')
    await act(async () => {
      pacingTab.click()
    })
    const delayInput = Array.from(dialog.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Post-iteration delay (ms)'))
      ?.querySelector('input') as HTMLInputElement
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(delayInput, '9000')
      delayInput.dispatchEvent(new Event('input', { bubbles: true }))
      delayInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const saveButton = Array.from(dialog.querySelectorAll('button'))
      .find(button => button.textContent?.includes('Save to run')) as HTMLButtonElement
    await act(async () => {
      saveButton.click()
    })
    await flush()

    expect(dialog.textContent).toContain('This run has started, so its runtime settings can no longer be edited.')
    expect(dialog.textContent).not.toContain('Runtime settings changed in another session')
    // The lifecycle state is refreshed so the dialog turns read-only.
    expect(getCount).toBe(2)
  })

  it('renders the read-only summary with layer sources once a run has started', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'run-1',
          group: 'Buyers',
          group_index: 0,
          script_id: 'script-imported',
          protocol: 'http',
          status: 'RUNNING',
          editable: false,
          revision: 'sha256:runtime-readonly',
          editable_reason: 'run is RUNNING; settings were locked when the run left the pre-start queue',
          editable_fields: ['pacing'],
          runtime_settings: {
            pacing: { type: 'fixed_delay', delay_ms: 500 },
            run_logic: { auto_transactions: 'actions' },
          },
          test_runtime_settings: { think_time: { type: 'fixed', mean_ms: 250 }, iterations: 8 },
          effective_settings: {
            pacing: { type: 'fixed_delay', delay_ms: 500 },
            think_time: { type: 'fixed', mean_ms: 250 },
            run_logic: { auto_transactions: 'actions' },
            browser_config: { headless: false },
          },
          imported_runtime_source: {
            files: {
              'default.cfg': {
                ThinkTime: { Options: 'NOTHINK', ThinkTimeRandomLow: '50' },
              },
            },
            dispositions: {
              'default.cfg': {
                ThinkTime: {
                  Options: { status: 'mapped', parity_id: 'think_time', fields: ['config.think_time.ignore'] },
                  ThinkTimeRandomLow: { status: 'non_applicable', note: 'random bounds unused for NOTHINK' },
                },
              },
            },
          },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="run-1" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />,
      )
    })
    await flush()

    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    expect(dialog.textContent).toContain('Read-only')
    expect(dialog.querySelector('.runtime-override-tabs')).toBeNull()
    const rows = Array.from(dialog.querySelectorAll('.group-run-settings-summary-row'))
    expect(rows.length).toBeGreaterThan(2)
    const pacingRow = rows.find(row => row.textContent?.includes('Pacing'))
    expect(pacingRow?.textContent).toContain('Pacing mode: Fixed delay')
    expect(pacingRow?.textContent).toContain('Group override')
    const thinkTimeRow = rows.find(row => row.textContent?.includes('Think time'))
    // The test row every group of this run inherits reads as the run's default, as in the editor.
    expect(thinkTimeRow?.textContent).toContain('Run default')
    const iterationsRow = rows.find(row => row.textContent?.includes('Iterations per VUser'))
    expect(iterationsRow?.textContent).toContain('—')
    expect(iterationsRow?.textContent).toContain('Group override')
    const browserConfigRow = rows.find(row => row.textContent?.includes('Browser config'))
    expect(browserConfigRow?.textContent).toContain('Run browser headless: Disabled')

    // The imported-source context panel renders the immutable run projection;
    // it must not fetch mutable library-script provenance.
    const imported = dialog.querySelector('.group-run-settings-imported') as HTMLElement
    expect(imported).not.toBeNull()
    expect(imported.textContent).toContain('default.cfg')
    expect(imported.textContent).toContain('NOTHINK')
    expect(imported.textContent).toContain('Mapped → config.think_time.ignore')
    expect(imported.textContent).toContain('Unused / not set')
    expect(imported.textContent).toContain('1 mapped')
    expect(fetchMock.mock.calls.some(([input]) => String(input).includes('/scripts/'))).toBe(false)
  })

  it('labels only the keys a partial group row lists as group overrides', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'run-1', group: 'Buyers', group_index: 0, script_id: 'script-1', protocol: 'http', status: 'RUNNING',
          editable: false, revision: 'sha256:partial', editable_reason: 'run is RUNNING', editable_fields: [],
          runtime_settings: {
            run_logic: { iterations: 5 },
            http: { request_timeout_ms: 5000 },
            override_fields: ['run_logic.iterations', 'http.request_timeout_ms'],
          },
          test_runtime_settings: { auto_transactions: 'actions' },
          effective_settings: { run_logic: { iterations: 5, auto_transactions: 'actions' }, http: { request_timeout_ms: 5000, version: '2' } },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => {
      root.render(<GroupRuntimeSettingsDialog testId="run-1" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />)
    })
    await flush()
    const rows = Array.from(document.querySelectorAll('.group-run-settings-summary-row'))
    const source = (label: string) => rows.find(row => row.querySelector('td')?.textContent === label)?.querySelector('.group-run-settings-source')?.textContent
    expect(source('Iterations per VUser')).toBe('Group override')
    expect(source('Automatic transaction wrapping')).toBe('Run default')
    expect(source('HTTP transport')).toBe('Group override (some fields)')
    expect(source('Run logic')).toBe('Group override (some fields)')
  })

  it('labels an empty v1 section as the layer that pins it whole', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'run-1', group: 'Buyers', group_index: 0, script_id: 'script-1', protocol: 'http', status: 'RUNNING',
          editable: false, revision: 'sha256:v1-empty', editable_reason: 'run is RUNNING', editable_fields: [],
          runtime_settings: { pacing: {}, error_handling: {} },
          test_runtime_settings: { think_time: {} },
          script_settings: { pacing: { type: 'fixed_delay', delay_ms: 100 }, think_time: { type: 'random', mean_ms: 100 }, error_handling: { snapshot_on_error: true }, log: { level: 'extended' } },
          effective_settings: {},
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => {
      root.render(<GroupRuntimeSettingsDialog testId="run-1" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />)
    })
    await flush()
    const rows = Array.from(document.querySelectorAll('.group-run-settings-summary-row'))
    const source = (label: string) => rows.find(row => row.querySelector('td')?.textContent === label)?.querySelector('.group-run-settings-source')?.textContent
    expect(source('Pacing')).toBe('Group override')
    // The read-only table uses the editor's provenance labels and badges.
    expect(source('Think time')).toBe('Run default')
    expect(rows.find(row => row.querySelector('td')?.textContent === 'Pacing')?.querySelector('.runtime-source-badge.source-group')).not.toBeNull()
    expect(source('Base URL')).toBe('Engine default')
    expect(source('Error handling')).toBe('Group override')
    expect(source('Think time')).toBe('Run default')
    expect(source('Logging')).toBe('Script value')
  })

  it('bounds the imported-source panel to the section cap with an overflow note', async () => {
    const manySections: Record<string, Record<string, string>> = {}
    for (let index = 0; index < 15; index++) {
      manySections[`Section${String(index).padStart(2, '0')}`] = { SomeKey: `value-${index}` }
    }
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'run-2',
          group: 'Buyers',
          group_index: 0,
          script_id: 'script-wide',
          protocol: 'http',
          status: 'RUNNING',
          editable: false,
          revision: 'sha256:runtime-wide',
          editable_reason: 'run is RUNNING; settings were locked when the run left the pre-start queue',
          editable_fields: ['pacing'],
          effective_settings: {},
          imported_runtime_source: {
            files: { 'default.cfg': Object.fromEntries(Object.entries(manySections).slice(0, 12)) },
            dispositions: {},
            truncated: true,
          },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="run-2" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />,
      )
    })
    await flush()

    const imported = document.querySelector('.group-run-settings-imported') as HTMLElement
    expect(imported).not.toBeNull()
    expect(imported.querySelectorAll('table').length).toBe(12)
    expect(imported.textContent).toContain('preview of the imported source is truncated')
  })

  it('closes on backdrop click via a single DialogLayer portal without leaving orphaned backdrop portals', async () => {
    const onClose = vi.fn()
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'run-backdrop',
          group: 'Buyers',
          group_index: 0,
          script_id: 'script-http',
          protocol: 'http',
          status: 'QUEUED',
          editable: true,
          revision: 'sha256:backdrop',
          editable_fields: [],
          effective_settings: {},
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })

    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="run-backdrop" groupName="Buyers" onClose={onClose} onSaved={() => {}} />,
      )
    })
    await flush()

    const overlays = document.body.querySelectorAll('.group-run-settings-overlay')
    expect(overlays.length).toBe(1)
    const overlay = overlays[0] as HTMLElement
    await act(async () => {
      overlay.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }))
      overlay.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('keeps monotone h2 -> h3 -> h4 -> h5 headings without skipping h4 on Errors, logging & diagnostics panels', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'run-headings',
          group: 'Buyers',
          group_index: 0,
          script_id: 'script-http',
          protocol: 'http',
          status: 'QUEUED',
          editable: true,
          revision: 'sha256:headings',
          editable_fields: ['log.level'],
          effective_settings: {},
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    }))

    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="run-headings" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />,
      )
    })
    await flush()

    const dialog = document.body.querySelector<HTMLElement>('.group-run-settings-dialog')!
    await openTab(dialog, 'Error Handling')

    const headings = Array.from(dialog.querySelectorAll<HTMLHeadingElement>('h2, h3, h4, h5, h6'))
      .map(el => Number(el.tagName.slice(1)))
    expect(headings).toEqual([2, 3, 4, 5, 4])
  })

  it('keeps monotone h2 -> h3 -> h4 headings without skipping h4 on single-panel Java VUser groups', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'run-java-headings',
          group: 'JavaWorkers',
          group_index: 0,
          script_id: 'script-java',
          protocol: 'java_vuser',
          status: 'QUEUED',
          editable: true,
          revision: 'sha256:java-headings',
          editable_fields: [],
          effective_settings: {},
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    }))

    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="run-java-headings" groupName="JavaWorkers" onClose={() => {}} onSaved={() => {}} />,
      )
    })
    await flush()

    const dialog = document.body.querySelector<HTMLElement>('.group-run-settings-dialog')!
    const assertMonotoneHeadings = () => {
      const headings = Array.from(dialog.querySelectorAll<HTMLHeadingElement>('h2, h3, h4, h5, h6'))
        .map(el => Number(el.tagName.slice(1)))
      expect(headings.length).toBeGreaterThan(2)
      expect(headings[0]).toBe(2)
      for (let i = 1; i < headings.length; i += 1) {
        expect(headings[i]).toBeLessThanOrEqual(headings[i - 1] + 1)
      }
      expect(headings).not.toContain(5)
    }

    openRuntimeView(dialog, 'transport_connections')
    await flush()
    assertMonotoneHeadings()

    openRuntimeView(dialog, 'protocol_behavior_session')
    await flush()
    assertMonotoneHeadings()
  })

  it('nests WebHttpTab subsections as h5 under h4 Web HTTP/HTML compatibility inside GroupRuntimeSettingsDialog', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'run-http-web-headings',
          group: 'WebBuyers',
          group_index: 0,
          script_id: 'script-http',
          protocol: 'http',
          status: 'QUEUED',
          editable: true,
          revision: 'sha256:web-headings',
          editable_fields: [],
          effective_settings: {},
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    }))

    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="run-http-web-headings" groupName="WebBuyers" onClose={() => {}} onSaved={() => {}} />,
      )
    })
    await flush()

    const dialog = document.body.querySelector<HTMLElement>('.group-run-settings-dialog')!
    openRuntimeView(dialog, 'protocol_behavior_session')
    await flush()

    const webPanel = dialog.querySelector('[data-override-panel="web_http"]')!
    expect(webPanel.querySelector(':scope > h4')?.textContent).toBe('Web HTTP/HTML compatibility')
    expect(Array.from(webPanel.querySelectorAll('h5')).map(h => h.textContent)).toContain('Download filters')
    expect(webPanel.querySelectorAll('.scenario-assignment-header h4')).toHaveLength(0)
  })

  it('nests Browser (Playwright) catalog subgroups as h5 under h4 inside GroupRuntimeSettingsDialog', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'run-browser-headings',
          group: 'BrowserBuyers',
          group_index: 0,
          script_id: 'script-browser',
          protocol: 'browser',
          status: 'QUEUED',
          editable: true,
          revision: 'sha256:browser-headings',
          editable_fields: [],
          effective_settings: {},
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    }))

    await act(async () => {
      root.render(
        <GroupRuntimeSettingsDialog testId="run-browser-headings" groupName="BrowserBuyers" onClose={() => {}} onSaved={() => {}} />,
      )
    })
    await flush()

    const dialog = document.body.querySelector<HTMLElement>('.group-run-settings-dialog')!
    openRuntimeView(dialog, 'target_identity')
    await flush()

    const browserPanel = dialog.querySelector('[data-override-panel="browser"]')!
    expect(browserPanel.querySelector('h4')?.textContent).toContain('Browser (Playwright)')
    expect(Array.from(browserPanel.querySelectorAll('h5')).map(h => h.textContent)).toContain('Browser identity')
    expect(browserPanel.querySelectorAll('.runtime-protocol-override-subheading').length).toBeGreaterThan(0)
    expect(Array.from(browserPanel.querySelectorAll('.runtime-protocol-override-subheading')).every(h => h.tagName === 'H5')).toBe(true)

    openRuntimeView(dialog, 'errors_logging_diagnostics')
    await flush()
    const diagnosticsBrowserPanel = dialog.querySelector('[data-override-panel="browser"]')!
    expect(diagnosticsBrowserPanel.querySelector('h4')?.textContent).toContain('Browser (Playwright)')
    expect(Array.from(diagnosticsBrowserPanel.querySelectorAll('.runtime-protocol-override-subheading')).every(h => h.tagName === 'H5')).toBe(true)
  })

  it('shows script transaction_sla and emitting_transaction_names in Transaction SLAs and saves partial override', async () => {
    let patchBody: { runtime_settings: RuntimeSettingsOverride & RuntimeOverrideFieldsExtension; fields: string[]; expected_revision: string } | undefined
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-settings') && init?.method === 'PATCH') {
        patchBody = JSON.parse(String(init.body))
        return jsonResponse({})
      }
      if (url.includes('/runtime-settings')) {
        return jsonResponse({
          test_id: 'run-tx-sla',
          group: 'Buyers',
          group_index: 0,
          script_id: 'script-tx-sla',
          script_name: 'Checkout',
          protocol: 'http',
          status: 'QUEUED',
          editable: true,
          revision: 'sha256:tx-sla',
          editable_fields: ['transaction_sla'],
          emitting_transaction_names: ['Login', 'Browse'],
          script_settings: {
            transaction_sla: {
              default_threshold_ms: 2000,
              transactions: { Login: { threshold_ms: 500, required_met_pct: 99 } },
            },
          },
          runtime_settings: {},
          effective_settings: {},
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    }))

    await act(async () => {
      root.render(<GroupRuntimeSettingsDialog testId="run-tx-sla" groupName="Buyers" onClose={() => {}} onSaved={() => {}} />)
    })
    await flush()

    const dialog = document.body.querySelector<HTMLElement>('.group-run-settings-dialog')!
    openRuntimeView(dialog, 'errors_logging_diagnostics')
    await flush()

    const loginRow = dialog.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Login"]')!
    expect(loginRow.textContent).toContain('≤ 500 ms · 99%')

    const input = loginRow.querySelector<HTMLInputElement>('input[aria-label="Override target (s) for Login"]')!
    await act(async () => {
      input.focus()
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, '0.35')
      input.dispatchEvent(new Event('input', { bubbles: true }))
      input.blur()
    })

    const saveBtn = Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Save to run')!
    await act(async () => saveBtn.click())
    await flush()

    expect(patchBody?.fields).toEqual(['transaction_sla'])
    expect(patchBody?.runtime_settings.override_fields).toEqual(['transaction_sla.transactions.Login'])
    expect(patchBody?.runtime_settings.transaction_sla).toEqual({
      transactions: { Login: { threshold_ms: 350 } },
    })
  })
})
