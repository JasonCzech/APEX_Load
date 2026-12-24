// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import ImportRuntimeSettingsTable from './ImportRuntimeSettingsTable'
import { ImportSettingsProvider } from './ImportSettingsContext'
import { resetImportRuntimeFieldRequests, runtimeSettingRows } from './importRuntimeSettingsModel'

const mocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../hooks/apiClient', async importOriginal => ({ ...await importOriginal<typeof import('../hooks/apiClient')>(), request: mocks.request }))

const SETTINGS_ENDPOINT = '/scripts/import/settings'
const postBodies = () => mocks.request.mock.calls.filter(call => call[0] === SETTINGS_ENDPOINT).map(call => JSON.parse(String(call[1]?.body)))
const lastPost = () => postBodies().slice(-1)[0]

let container: HTMLDivElement
let root: Root
beforeEach(() => {
 resetImportRuntimeFieldRequests()
 mocks.request.mockReset()
 mocks.request.mockImplementation(async (endpoint: string, init?: { body?: string }) => endpoint === SETTINGS_ENDPOINT
  ? { script: JSON.parse(String(init?.body)).script, validation_issues: [], findings: [], readiness: { replay_ready: true, promotion_ready: true }, secret_binding_requirements: [] }
  : null)
 container = document.createElement('div')
 document.body.append(container)
 root = createRoot(container)
})
afterEach(async () => {
 await act(async () => root.unmount())
 container.remove()
})

const draft = (protocol: string, config: Record<string, unknown>): ScriptDefinition => ({ name: `${protocol} draft`, version: '1.0', protocol, config: config as unknown as ScriptDefinition['config'], actions: [] })
const render = (script: ScriptDefinition) => act(async () => root.render(<ImportSettingsProvider script={script} disabled={false} onApplied={vi.fn()} onBusyChange={vi.fn()}><ImportRuntimeSettingsTable script={script} /></ImportSettingsProvider>))
const button = (text: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(item => item.textContent === text)
const click = (text: string) => act(async () => button(text)!.click())
const showGroup = (name: string) => act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.import-canonical-group-nav button')).find(item => item.textContent?.startsWith(name))!.click())
const rowFor = (path: string) => Array.from(container.querySelectorAll('tr')).find(row => row.querySelector('code')?.textContent === path.replace(/^config\./, ''))
const type = (element: HTMLInputElement | HTMLTextAreaElement, value: string) => act(async () => {
 const prototype = element instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
 Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
 element.dispatchEvent(new Event('input', { bubbles: true }))
})

describe('import review map, list and object settings', () => {
 it('lists maps and editable lists, and run blocks and rate stages for review only', () => {
  const script = draft('http', {
   base_url: 'https://example.test',
   http: { default_headers: { 'X-Tenant': 'west' } },
   run_logic: { blocks: [{ name: 'Browse', actions: ['home'] }] },
   pacing: { rate_stages: [{ duration_ms: 1000, tps: 5 }, { duration_ms: 2000, tps: 10 }] },
  })
  const rows = runtimeSettingRows(script)['Additional APEX settings']
  const byPath = (path: string) => rows.find(row => row.path === path)
  expect(byPath('config.http.default_headers')?.field).toMatchObject({ type: 'key_value_map', category: 'HTTP' })
  expect(byPath('config.http.default_headers')?.field?.readOnly).toBeUndefined()
  expect(byPath('config.run_logic.blocks')?.field).toMatchObject({ type: 'object_list', readOnly: true })
  expect(byPath('config.run_logic.blocks')?.note).toContain('edit it in Author after import')
  expect(byPath('config.pacing.rate_stages')?.field?.readOnly).toBe(true)
  // Unset review-only lists have nothing to show; unset editable ones join the inventory.
  expect(byPath('config.results.csv_exports')).toBeUndefined()
  expect(byPath('config.web_runtime.content_checks')?.field?.type).toBe('object_list')
 })

 it('shows review-only lists as a summary without an edit action', async () => {
  await render(draft('http', { base_url: 'https://example.test', run_logic: { blocks: [{ name: 'Browse' }, { name: 'Checkout' }] } }))
  await showGroup('Run logic & pacing')
  const blocks = rowFor('config.run_logic.blocks')!
  expect(blocks.textContent).toContain('2 entries: Browse, Checkout')
  // The group's other settings are editable; the review-only list offers no control.
  await click('Edit Run logic & pacing')
  expect(rowFor('config.run_logic.blocks')!.querySelector('input, textarea, select')).toBeNull()
  expect(rowFor('config.run_logic.blocks')!.textContent).toContain('2 entries: Browse, Checkout')
 })

 it('edits SOAP namespaces as a key/value table and posts the map', async () => {
  await render(draft('soap', { base_url: 'https://soap.example.test', soap: { namespaces: { tns: 'urn:billing' } } }))
  await showGroup('Protocol behavior & session')
  expect(rowFor('config.soap.namespaces')?.textContent).toContain('1 entry: tns=urn:billing')
  await click('Edit Protocol behavior & session')
  await type(container.querySelector<HTMLInputElement>('[aria-label="New SOAP: XML namespace declarations key"]')!, 'ns2')
  await type(container.querySelector<HTMLInputElement>('[aria-label="New SOAP: XML namespace declarations value"]')!, 'urn:orders')
  await click('Add entry')
  await click('Apply Protocol behavior & session')
  expect(lastPost()?.changes).toEqual([{ path: 'config.soap.namespaces', value: { tns: 'urn:billing', ns2: 'urn:orders' } }])
 })

 it('edits Appium capabilities as JSON and never queues text that is not an object', async () => {
  await render(draft('appium', { appium: { server_url: 'http://127.0.0.1:4723', capabilities: { 'appium:deviceName': 'Pixel' } } }))
  await showGroup('Protocol behavior & session')
  await click('Edit Protocol behavior & session')
  const editor = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Appium: Desired device capabilities"]')!
  await type(editor, '{"platformName": ')
  expect(editor.getAttribute('aria-invalid')).toBe('true')
  expect(container.textContent).toContain('Enter a JSON object')
  await type(editor, '["not", "an object"]')
  expect(editor.getAttribute('aria-invalid')).toBe('true')
  await type(editor, '{"platformName": "Android", "appium:deviceName": "Pixel"}')
  expect(editor.getAttribute('aria-invalid')).toBe('false')
  await click('Apply Protocol behavior & session')
  expect(lastPost()?.changes).toEqual([{ path: 'config.appium.capabilities', value: { platformName: 'Android', 'appium:deviceName': 'Pixel' } }])
 })

 it('edits an Appium device list with the device list editor, never as JSON', async () => {
  await render(draft('appium', { appium: { server_url: 'http://127.0.0.1:4723', provider: { name: 'kobiton' }, devices: [{ udid: '[REDACTED:a1b2c3]' }, { udid: 'R5CT20ABCDE' }] } }))
  await showGroup('Target & identity')
  expect(rowFor('config.appium.devices')?.textContent).toContain('1. device a1b2c3 (kept); 2. udid set')
  expect(container.innerHTML).not.toMatch(/REDACTED|R5CT20ABCDE/)
  await click('Edit Target & identity')
  expect(rowFor('config.appium.devices')!.querySelector('textarea')).toBeNull()
  expect(container.querySelector<HTMLInputElement>('[aria-label="Device 1 UDID"]')?.value).toBe('device a1b2c3 (kept)')
  // The provider's fields: only Kobiton has device groups.
  expect(container.querySelector('[aria-label="Device 2 Device group"]')).not.toBeNull()
  await type(container.querySelector<HTMLInputElement>('[aria-label="Device 1 OS version"]')!, '17')
  await click('Apply Target & identity')
  expect(lastPost()?.changes).toEqual([{ path: 'config.appium.devices', value: [{ udid: '[REDACTED:a1b2c3]', platform_version: '17' }, { udid: 'R5CT20ABCDE' }] }])
 })

 it('lists JMS connection properties and offers raw Kafka properties for removal only', async () => {
  const jms = runtimeSettingRows(draft('jms-solace', { jms: { properties: { recorded_username: 'svc-orders' } } }))['Additional APEX settings']
  expect(jms.find(row => row.path === 'config.jms.properties')?.field).toMatchObject({ type: 'key_value_map', category: 'JMS' })

  await render(draft('kafka', { kafka: { brokers: ['broker:9092'], properties: { 'linger.ms': '5' } } }))
  await showGroup('Protocol behavior & session')
  await click('Edit Protocol behavior & session')
  expect(container.querySelector('[aria-label="New Kafka: Additional Kafka client properties key"]')).toBeNull()
  expect(container.textContent).toContain('Raw Kafka client properties are not executable')
  expect(container.textContent).toContain('Use the typed Kafka settings instead.')
  expect(container.textContent).not.toContain('java_http')
  await click('Remove value')
  await click('Apply Protocol behavior & session')
  expect(lastPost()?.changes).toEqual([{ path: 'config.kafka.properties', value: null }])
 })

 it('offers java_http settings validation always rejects only for removal', () => {
  const rows = runtimeSettingRows(draft('java_http', { java_http: { codec: 'java_serialized_object_base64', request_mapping: { id: 'order.id' }, extractor_type: 'regex' } }))['Additional APEX settings']
  expect(rows.find(row => row.path === 'config.java_http.request_mapping')?.field?.clearOnly).toBe(true)
  expect(rows.find(row => row.path === 'config.java_http.extractor_type')?.field?.clearOnly).toBe(true)
 })

 it('offers browser session settings only once the draft has session identities', () => {
  const paths = (config: Record<string, unknown>) => runtimeSettingRows(draft('browser', config))['Additional APEX settings'].map(row => row.path)
  const without = paths({ browser: { headless: true } })
  expect(without).not.toContain('config.browser.session.strategy')
  expect(without).not.toContain('config.browser.session.jwt.login_url')
  const withIdentities = paths({ browser: { session: { identities: [{ username: 'observer-1' }] } } })
  expect(withIdentities).toContain('config.browser.session.strategy')
  expect(withIdentities).toContain('config.browser.session.identities')
 })
})
