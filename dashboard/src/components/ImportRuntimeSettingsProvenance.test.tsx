// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import { ApiError } from '../hooks/apiClient'
import ImportRuntimeSettingsTable from './ImportRuntimeSettingsTable'
import { ImportSettingsProvider, type SettingsResult } from './ImportSettingsContext'
import { resetImportRuntimeFieldRequests } from './importRuntimeSettingsModel'

const mocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../hooks/apiClient', async importOriginal => ({ ...await importOriginal<typeof import('../hooks/apiClient')>(), request: mocks.request }))

const FIELDS_ENDPOINT = '/scripts/import/settings/fields'
const postCalls = () => mocks.request.mock.calls.filter(call => call[0] === '/scripts/import/settings')

const loadRunnerDraft = (): ScriptDefinition => ({
 name: 'Imported',
 version: '1.0',
 protocol: 'http',
 config: { base_url: 'https://example.test', http: { request_timeout_ms: 3000 } },
 actions: [],
 metadata: { import: { source: 'loadrunner', preserved: {
  runtime_files: { 'default.cfg': { Web: { KeepAlive: 'Yes', CustomDecisionKey: 'needs-review', Superseded: '5' } } },
  runtime_setting_dispositions: { 'default.cfg': { Web: {
   KeepAlive: { status: 'mapped', parity_id: 'http_keepalive', fields: ['config.http.keep_alive'] },
   CustomDecisionKey: { status: 'partial', parity_id: 'http_decision', reason: 'manual_review' },
   Superseded: { status: 'non_applicable', note: 'Replaced by a newer setting.' },
  } } },
  runtime_settings_parity: [
   { id: 'http_keepalive', area: 'HTTP', concept: 'Keep-alive', status: 'executed', fields: ['config.http.keep_alive'] },
   { id: 'http_decision', area: 'HTTP', concept: 'Custom decision', status: 'partial' },
  ],
 } } },
})

let container: HTMLDivElement
let root: Root
beforeEach(() => {
 resetImportRuntimeFieldRequests()
 mocks.request.mockReset()
 container = document.createElement('div')
 document.body.append(container)
 root = createRoot(container)
})
afterEach(async () => {
 await act(async () => root.unmount())
 container.remove()
})

const buttons = (selector = 'button') => Array.from(container.querySelectorAll<HTMLButtonElement>(selector))
const button = (text: string) => buttons().find(item => item.textContent === text)!
const shownCount = () => Number(container.querySelector('.import-runtime-content > [role="status"]')?.textContent?.match(/(\d+) settings shown/)?.[1])
const content = () => container.querySelector('.import-runtime-content')?.textContent || ''
const setInput = (label: string, value: string) => {
 const input = container.querySelector<HTMLInputElement>(`[aria-label="${label}"]`)!
 Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value)
 input.dispatchEvent(new Event('input', { bubbles: true }))
}
const provenance = (option: string) => buttons('.import-provenance-filter-bar button').find(item => item.textContent?.startsWith(option))!
const provenanceCount = (option: string) => Number(provenance(option).textContent?.match(/\((\d+)\)/)?.[1])
const group = (name: string) => buttons('.import-canonical-group-nav button').find(item => item.textContent?.startsWith(name))!
const groupCount = (name: string) => Number(group(name).textContent?.slice(name.length).match(/^(\d+)/)?.[1])

// Re-renders with the applied draft, as the import hosts do.
function Host({ initial, onApplied }: { initial: ScriptDefinition; onApplied?: (result: SettingsResult) => void }) {
 const [draft, setDraft] = useState(initial)
 return <ImportSettingsProvider script={draft} disabled={false} onApplied={result => { onApplied?.(result); setDraft(result.script) }} onBusyChange={vi.fn()}>
  <ImportRuntimeSettingsTable script={draft} />
 </ImportSettingsProvider>
}

describe('import provenance filter', () => {
 it('offers All, Modified, Imported and Default, each counting exactly the rows it shows', async () => {
  await act(async () => root.render(<Host initial={loadRunnerDraft()} />))
  expect(buttons('.import-provenance-filter-bar button').map(item => item.textContent?.replace(/\s*\(\d+\)$/, ''))).toEqual(['All settings', 'Modified', 'Imported', 'Default'])

  await act(async () => provenance('All settings').click())
  // Not applicable rows count toward All settings, so the filter shows them too.
  expect(container.querySelector('section[aria-label="Not applicable"]')).not.toBeNull()
  expect(shownCount()).toBe(provenanceCount('All settings'))

  await act(async () => provenance('Imported').click())
  expect(container.querySelector('section[aria-label="Requires decision"]')).not.toBeNull()
  expect(container.querySelector('section[aria-label="Mapped for replay"]')).not.toBeNull()
  // The importer also set the base URL and request timeout without reporting
  // a source mapping: they are imported values too, unset settings are not.
  const unmapped = container.querySelector('section[aria-label="Additional APEX settings"]')?.textContent || ''
  expect(unmapped).toContain('Base URL')
  expect(unmapped).toContain('Request timeout (ms)')
  expect(unmapped).not.toContain('HTTP version')
  expect(provenanceCount('Imported')).toBe(5)
  expect(shownCount()).toBe(5)

  await act(async () => provenance('Default').click())
  expect(content()).toContain('HTTP version')
  expect(content()).not.toContain('Request timeout (ms)')
  expect(shownCount()).toBe(provenanceCount('Default'))

  expect(provenanceCount('Modified')).toBe(0)
  await act(async () => provenance('All settings').click())
  await act(async () => button('Edit Transport & connections').click())
  await act(async () => setInput('HTTP: Request timeout (ms)', '4500'))
  expect(provenanceCount('Modified')).toBe(1)
  await act(async () => provenance('Modified').click())
  expect(shownCount()).toBe(1)
  expect(content()).toContain('Request timeout (ms)')
 })

 it('counts each canonical group as the rows the group shows once selected', async () => {
  await act(async () => root.render(<Host initial={loadRunnerDraft()} />))
  // The not-applicable Web row files under Transport & connections but stays hidden there.
  for (const name of ['Transport & connections', 'Errors, logging & diagnostics', 'All sections']) {
   const expected = groupCount(name)
   await act(async () => group(name).click())
   expect(shownCount(), name).toBe(expected)
  }
 })
})

const harDraft = (): ScriptDefinition => ({
 name: 'Recorded',
 version: '1.0',
 protocol: 'http',
 config: { base_url: 'https://shop.example.test', http: { request_timeout_ms: 3000 } },
 actions: [],
 metadata: { import: { source: 'har' } },
})
const statusText = () => container.querySelector('.import-runtime-content > [role="status"]')?.textContent || ''
const rowFor = (path: string) => Array.from(container.querySelectorAll('tr')).find(row => row.querySelector('code')?.textContent === path.replace(/^config\./, ''))

describe('imported values without source mapping', () => {
 it('counts the values an importer set without parity metadata as Imported and shows them as imported', async () => {
  mocks.request.mockImplementation(async (endpoint: string, init?: { body?: string }) => endpoint === '/scripts/import/settings'
   ? { script: { ...harDraft(), config: { ...harDraft().config, http: { request_timeout_ms: 4500 } } }, validation_issues: [], findings: [], readiness: { replay_ready: true, promotion_ready: true }, secret_binding_requirements: [], body: init?.body }
   : null)
  await act(async () => root.render(<Host initial={harDraft()} />))
  expect(provenanceCount('Imported')).toBe(2)
  await act(async () => provenance('Imported').click())
  expect(shownCount()).toBe(2)
  expect(content()).toContain('Base URL')
  expect(content()).toContain('Request timeout (ms)')
  expect(content()).not.toContain('HTTP version')
  const timeout = rowFor('config.http.request_timeout_ms')!
  expect(timeout.querySelector('td')?.textContent).toBe('3000')
  expect(timeout.textContent).toContain('Source detail: No source mapping reported')

  // After an applied edit the Imported value column still shows what the import set.
  await act(async () => button('Edit Transport & connections').click())
  await act(async () => setInput('HTTP: Request timeout (ms)', '4500'))
  await act(async () => button('Apply Transport & connections').click())
  expect(rowFor('config.http.request_timeout_ms')!.querySelector('td')?.textContent).toBe('3000')
  expect(provenanceCount('Imported')).toBe(2)
 })
})

describe('review table state', () => {
 it('names the active provenance filter in the search status', async () => {
  await act(async () => root.render(<Host initial={harDraft()} />))
  await act(async () => provenance('Modified').click())
  const search = container.querySelector<HTMLInputElement>('input[type="search"]')!
  await act(async () => {
   Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(search, 'timeout')
   search.dispatchEvent(new Event('input', { bubbles: true }))
  })
  expect(statusText()).toContain('Modified settings only')
 })

 it('marks the canonical group being edited and marks modified rows', async () => {
  await act(async () => root.render(<Host initial={harDraft()} />))
  await act(async () => provenance('All settings').click())
  expect(group('Transport & connections').textContent).not.toContain('Editing')
  await act(async () => button('Edit Transport & connections').click())
  expect(group('Transport & connections').textContent).toContain('· Editing')
  expect(group('Think time').textContent).not.toContain('Editing')
  await act(async () => setInput('HTTP: Request timeout (ms)', '4500'))
  const timeout = rowFor('config.http.request_timeout_ms')!
  expect(timeout.getAttribute('data-modified')).toBe('true')
  expect(timeout.querySelector('th')?.textContent).toContain('Modified')
  expect(rowFor('config.base_url')!.hasAttribute('data-modified')).toBe(false)
 })

 it('pins only pending edit actions once several groups are editable', async () => {
  await act(async () => root.render(<Host initial={harDraft()} />))
  await act(async () => provenance('All settings').click())
  const bars = () => Array.from(container.querySelectorAll('.import-category-editbar'))
  expect(bars()).toHaveLength(1)
  expect(bars()[0].classList.contains('is-static')).toBe(true)
  expect(bars()[0].querySelectorAll(':scope > span').length).toBeGreaterThan(2)
  await act(async () => button('Edit Transport & connections').click())
  const [pinned, idle] = bars()
  expect(pinned.classList.contains('is-static')).toBe(false)
  expect(Array.from(pinned.querySelectorAll('button')).map(item => item.textContent)).toEqual(['Review Transport & connections edits', 'Apply Transport & connections', 'Cancel'])
  expect(idle.classList.contains('is-static')).toBe(true)
  expect(idle.textContent).not.toContain('Apply')
 })

 it('drops a pending change edited back to the draft value', async () => {
  await act(async () => root.render(<Host initial={harDraft()} />))
  await act(async () => provenance('All settings').click())
  await act(async () => button('Edit Transport & connections').click())
  await act(async () => setInput('HTTP: Request timeout (ms)', '4500'))
  expect(provenanceCount('Modified')).toBe(1)
  await act(async () => setInput('HTTP: Request timeout (ms)', '3000'))
  expect(provenanceCount('Modified')).toBe(0)
  const keepAlive = container.querySelector<HTMLSelectElement>('[aria-label="HTTP: Keep connections alive"]')!
  await act(async () => { keepAlive.value = 'false'; keepAlive.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(provenanceCount('Modified')).toBe(1)
  await act(async () => { keepAlive.value = ''; keepAlive.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(provenanceCount('Modified')).toBe(0)
  await act(async () => button('Apply Transport & connections').click())
  expect(postCalls()).toHaveLength(0)
 })

 it('keeps the value while a number field holds text that is not a number', async () => {
  await act(async () => root.render(<Host initial={harDraft()} />))
  await act(async () => group('Transport & connections').click())
  await act(async () => button('Edit Transport & connections').click())
  const input = container.querySelector<HTMLInputElement>('[aria-label="HTTP: Request timeout (ms)"]')!
  Object.defineProperty(input, 'validity', { configurable: true, value: { badInput: true } })
  await act(async () => setInput('HTTP: Request timeout (ms)', ''))
  expect(input.getAttribute('aria-invalid')).toBe('true')
  expect(provenanceCount('Modified')).toBe(0)
  await act(async () => button('Apply Transport & connections').click())
  expect(postCalls()).toHaveLength(0)
 })
})

describe('reset actions', () => {
 it('resets a pending edit to the imported value or to the default', async () => {
  await act(async () => root.render(<Host initial={loadRunnerDraft()} />))
  await act(async () => provenance('All settings').click())
  await act(async () => button('Edit Transport & connections').click())
  const timeout = () => container.querySelector<HTMLInputElement>('[aria-label="HTTP: Request timeout (ms)"]')!
  expect(container.querySelector('[aria-label="Reset HTTP: Request timeout (ms) to imported value"]')).toBeNull()

  await act(async () => setInput('HTTP: Request timeout (ms)', '4500'))
  await act(async () => container.querySelector<HTMLButtonElement>('[aria-label="Reset HTTP: Request timeout (ms) to imported value"]')!.click())
  expect(timeout().value).toBe('3000')

  await act(async () => container.querySelector<HTMLButtonElement>('[aria-label="Reset HTTP: Request timeout (ms) to default"]')!.click())
  expect(timeout().value).toBe('')
  mocks.request.mockResolvedValueOnce({ script: { ...loadRunnerDraft(), config: { base_url: 'https://example.test' } }, findings: [], readiness: {}, secret_binding_requirements: [] })
  await act(async () => button('Apply Transport & connections').click())
  expect(JSON.parse(postCalls()[0][1].body).changes).toEqual([{ path: 'config.http.request_timeout_ms', value: null }])
 })

 it('marks an applied edit Modified and restores the imported value after the draft rotates', async () => {
  const draft = loadRunnerDraft()
  const applied = { ...draft, config: { ...draft.config, http: { request_timeout_ms: 4500 } } }
  await act(async () => root.render(<Host initial={draft} />))
  await act(async () => provenance('All settings').click())
  await act(async () => button('Edit Transport & connections').click())
  await act(async () => setInput('HTTP: Request timeout (ms)', '4500'))
  mocks.request.mockResolvedValueOnce({ script: applied, findings: [], readiness: {}, secret_binding_requirements: [] })
  await act(async () => button('Apply Transport & connections').click())
  expect(provenanceCount('Modified')).toBe(1)

  await act(async () => button('Edit Transport & connections').click())
  await act(async () => container.querySelector<HTMLButtonElement>('[aria-label="Reset HTTP: Request timeout (ms) to imported value"]')!.click())
  mocks.request.mockResolvedValueOnce({ script: draft, findings: [], readiness: {}, secret_binding_requirements: [] })
  await act(async () => button('Apply Transport & connections').click())
  expect(JSON.parse(postCalls()[1][1].body).changes).toEqual([{ path: 'config.http.request_timeout_ms', value: 3000 }])
 })
})

describe('apply errors', () => {
 it('shows a group issue that names another setting on that setting', async () => {
  const draft = loadRunnerDraft()
  await act(async () => root.render(<Host initial={draft} />))
  await act(async () => provenance('All settings').click())
  await act(async () => button('Edit Errors, logging & diagnostics').click())
  await act(async () => setInput('Diagnostics: Retained exchange limit', '50'))
  const issue = 'config.results.message_detail.mode must be off, errors, sampled, or adaptive'
  mocks.request.mockRejectedValueOnce(new ApiError('Check the highlighted settings', 422, { field_errors: { category: issue } }))
  await act(async () => button('Apply Errors, logging & diagnostics').click())
  const modeControl = container.querySelector('[aria-label="Diagnostics: Exchange capture"]')!.closest('label')!
  expect(modeControl.querySelector('[role="alert"]')?.textContent).toBe(issue)
 })
})

describe('served field list', () => {
 it('loads the field list for the script protocol and uses its fields and options', async () => {
  mocks.request.mockImplementation((endpoint: string) => Promise.resolve(endpoint.startsWith(FIELDS_ENDPOINT) ? {
   groups: [],
   fields: [
    { path: 'config.http.future_limit', category: 'HTTP', group: 'transport_connections', label: 'Future limit', type: 'int' },
    { path: 'config.think_time.type', category: 'Think time', group: 'think_time', type: 'select', options: ['none', 'fixed'] },
   ],
  } : undefined))
  const draft = loadRunnerDraft()
  await act(async () => root.render(<Host initial={draft} />))
  expect(mocks.request).toHaveBeenCalledWith(`${FIELDS_ENDPOINT}?protocol=http`)
  await act(async () => provenance('All settings').click())
  expect(content()).toContain('Future limit')
  await act(async () => button('Edit Think time').click())
  const mode = container.querySelector<HTMLSelectElement>('[aria-label="Think time: Mode"]')!
  expect(Array.from(mode.options).map(option => option.value)).toEqual(['', 'none', 'fixed'])
 })

 it('keeps the offline catalog when the field list cannot load', async () => {
  mocks.request.mockRejectedValue(new Error('offline'))
  await act(async () => root.render(<Host initial={{ ...loadRunnerDraft(), protocol: 'soap' }} />))
  expect(mocks.request).toHaveBeenCalledWith(`${FIELDS_ENDPOINT}?protocol=soap`)
  await act(async () => provenance('All settings').click())
  expect(content()).toContain('Fail action on SOAP fault')
  expect(content()).toContain('HTTP version')
 })
})

describe('credential reference fields', () => {
 it('keeps an imported proxy username readable and says a new value needs a Credentials reference', async () => {
  const draft: ScriptDefinition = { ...loadRunnerDraft(), metadata: undefined }
  draft.config.http = { ...draft.config.http, proxy: { username: 'svc-proxy' } }
  await act(async () => root.render(<Host initial={draft} />))
  await act(async () => group('Security, proxy & auth').click())
  await act(async () => button('Edit Security, proxy & auth').click())
  const input = container.querySelector<HTMLInputElement>('[aria-label="HTTP: Proxy username"]')!
  expect(input.type).toBe('text')
  expect(input.value).toBe('svc-proxy')
  expect(input.closest('label')?.textContent).toContain('{{secret.PROXY_USER}}')
 })
})

describe('remaining protocol families', () => {
 const messagingDraft = (protocol: string, config: ScriptDefinition['config']): ScriptDefinition => ({ name: 'Imported', version: '1.0', protocol, config, actions: [], metadata: { import: { source: 'jmeter' } } })
 const pressed = () => buttons('.import-canonical-group-nav button').find(item => item.getAttribute('aria-pressed') === 'true')?.textContent?.replace(/\d+$/, '')
 // The canonical group a setting is filed under, from its row.
 const groupOf = (path: string) => rowFor(path)?.getAttribute('data-canonical-group') ?? ''
 const selectValue = (label: string, value: string) => {
  const select = container.querySelector<HTMLSelectElement>(`[aria-label="${label}"]`)!
  select.value = value
  select.dispatchEvent(new Event('change', { bubbles: true }))
 }

 it('edits imported Kafka settings offline by canonical group and resubmits only what changed, keeping the imported SASL password', async () => {
  mocks.request.mockImplementation((endpoint: string) => endpoint.startsWith(FIELDS_ENDPOINT) ? Promise.reject(new Error('offline')) : Promise.resolve(undefined))
  const draft = messagingDraft('kafka', { base_url: '', kafka: { brokers: ['broker-1:9093'], topic: 'orders', security_protocol: 'sasl_ssl', sasl_mechanism: 'plain', sasl_username: '$ConnectionString', sasl_password: 'imported-script-value', producer: { linger_ms: 5 } } } as ScriptDefinition['config'])
  await act(async () => root.render(<Host initial={draft} />))
  // The review opens on a canonical group; Kafka settings file under several.
  expect(['Target & identity', 'Transport & connections', 'Security, proxy & auth']).toContain(pressed())
  await act(async () => group('Security, proxy & auth').click())
  await act(async () => button('Edit Security, proxy & auth').click())
  const password = container.querySelector<HTMLInputElement>('[aria-label="Kafka: SASL password"]')!
  expect(password.value).toBe('imported-script-value')
  expect(password.closest('label')?.textContent).toContain('{{secret.NAME}}')
  // Only the values the import POST accepts are offered.
  expect(Array.from(container.querySelector<HTMLSelectElement>('[aria-label="Kafka: Kafka security protocol"]')!.options).map(option => option.value)).toEqual(['', 'plaintext', 'ssl', 'sasl_plaintext', 'sasl_ssl'])
  await act(async () => button('Cancel').click())
  await act(async () => group('Transport & connections').click())
  expect(content()).toContain('Producer batch linger delay (ms)')
  await act(async () => button('Edit Transport & connections').click())
  await act(async () => setInput('Kafka: Producer batch linger delay (ms)', '10'))
  mocks.request.mockImplementation((endpoint: string) => Promise.resolve(endpoint === '/scripts/import/settings' ? { script: draft, findings: [], readiness: {}, secret_binding_requirements: [], validation_issues: [] } : undefined))
  await act(async () => button('Apply Transport & connections').click())
  const body = JSON.parse(postCalls()[0][1].body)
  // A group applies atomically under its catalog group id.
  expect(body.category).toBe('transport_connections')
  expect(body.changes).toEqual([{ path: 'config.kafka.producer.linger_ms', value: 10 }])
 })

 it('opens an Event Hubs import on a canonical group and offers the served secret as a Credentials reference', async () => {
  mocks.request.mockImplementation((endpoint: string) => Promise.resolve(endpoint.startsWith(FIELDS_ENDPOINT) ? { groups: [], fields: [
   { path: 'config.eventhubs.connection_string', category: 'Event Hubs', group: 'target_identity', label: 'Event Hubs SAS connection string', type: 'text', secret: true },
   { path: 'config.eventhubs.consumer_mode', category: 'Event Hubs', group: 'protocol_behavior_session', label: 'Consumer execution mode', type: 'select', options: ['observer', 'processor'] },
  ] } : undefined))
  const draft = messagingDraft('eventhubs', { eventhubs: { namespace: 'ns.servicebus.windows.net', event_hub: 'orders', auth_type: 'connection_string', connection_string: 'Endpoint=sb://ns/;SharedAccessKeyName=send;SharedAccessKey=imported' } } as ScriptDefinition['config'])
  await act(async () => root.render(<Host initial={draft} />))
  expect(mocks.request).toHaveBeenCalledWith(`${FIELDS_ENDPOINT}?protocol=eventhubs`)
  // The review opens on a canonical group, not an Event Hubs section.
  expect(pressed()).not.toBe('All sections')
  await act(async () => group('All sections').click())
  const connectionGroup = groupOf('config.eventhubs.connection_string')
  await act(async () => button(`Edit ${connectionGroup}`).click())
  const connection = container.querySelector<HTMLInputElement>('[aria-label="Event Hubs: Event Hubs SAS connection string"]')!
  expect(connection.value).toContain('SharedAccessKeyName=send')
  expect(connection.closest('label')?.textContent).toContain('{{secret.NAME}}')
  await act(async () => { const reveal = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find(input => input.parentElement?.textContent?.includes('unconfigured APEX settings')); reveal?.click() })
  await act(async () => button('Cancel').click())
  const modeGroup = groupOf('config.eventhubs.consumer_mode')
  await act(async () => button(`Edit ${modeGroup}`).click())
  expect(Array.from(container.querySelector<HTMLSelectElement>('[aria-label="Event Hubs: Consumer execution mode"]')!.options).map(option => option.value)).toEqual(['', 'observer', 'processor'])
  // Other families' unset settings stay out of an Event Hubs review.
  expect(container.querySelector('[aria-label^="Kafka:"]')).toBeNull()
  await act(async () => selectValue('Event Hubs: Consumer execution mode', 'processor'))
  mocks.request.mockImplementation((endpoint: string) => Promise.resolve(endpoint === '/scripts/import/settings' ? { script: draft, findings: [], readiness: {}, secret_binding_requirements: [], validation_issues: [] } : undefined))
  await act(async () => button(`Apply ${modeGroup}`).click())
  expect(JSON.parse(postCalls()[0][1].body)).toMatchObject({ category: 'protocol_behavior_session', changes: [{ path: 'config.eventhubs.consumer_mode', value: 'processor' }] })
 })

 it('files Java over HTTP settings under their canonical group, which the import POST accepts', async () => {
  mocks.request.mockImplementation((endpoint: string) => endpoint.startsWith(FIELDS_ENDPOINT) ? Promise.reject(new Error('offline')) : Promise.resolve(undefined))
  const draft = messagingDraft('java_http', { base_url: 'https://example.test', java_http: { content_type: 'application/x-java-serialized-object' } } as ScriptDefinition['config'])
  await act(async () => root.render(<Host initial={draft} />))
  await act(async () => group('Protocol behavior & session').click())
  await act(async () => button('Edit Protocol behavior & session').click())
  // The control still names the Java HTTP section it comes from.
  await act(async () => setInput('Java HTTP: Default Accept header', 'application/json'))
  mocks.request.mockImplementation((endpoint: string) => Promise.resolve(endpoint === '/scripts/import/settings' ? { script: draft, findings: [], readiness: {}, secret_binding_requirements: [], validation_issues: [] } : undefined))
  await act(async () => button('Apply Protocol behavior & session').click())
  expect(JSON.parse(postCalls()[0][1].body)).toMatchObject({ category: 'protocol_behavior_session', changes: [{ path: 'config.java_http.accept', value: 'application/json' }] })
 })
})
