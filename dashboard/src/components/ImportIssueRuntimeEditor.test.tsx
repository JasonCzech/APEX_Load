// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import ImportIssueRuntimeEditor from './ImportIssueRuntimeEditor'
import { ImportSettingsProvider } from './ImportSettingsContext'
import { resetImportRuntimeFieldRequests } from './importRuntimeSettingsModel'
const mock = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../hooks/apiClient', async original => ({ ...await original<typeof import('../hooks/apiClient')>(), request: mock.request }))
const FIELDS_ENDPOINT = '/scripts/import/settings/fields'
// The settings POSTs, leaving out the served field list requests.
const settingsCalls = () => mock.request.mock.calls.filter(([endpoint]) => !String(endpoint).startsWith(FIELDS_ENDPOINT))
afterEach(() => { resetImportRuntimeFieldRequests(); mock.request.mockReset() })

it('edits runtime differences in place with a selection-sensitive preview before applying', async () => {
 const script = { name: 'Draft', version: '1', protocol: 'http', config: { base_url: 'https://example.test', http: { receive_buffer_bytes: 100 } }, actions: [], metadata: { import: { preserved: { runtime_files: { 'default.cfg': { HTTP: { NetBufSize: '100' } } }, runtime_setting_dispositions: { 'default.cfg': { HTTP: { NetBufSize: { status: 'partial', parity_id: 'buffer', fields: ['config.http.receive_buffer_bytes'] } } } }, runtime_settings_parity: [{ id: 'buffer', area: 'HTTP', concept: 'Buffer', status: 'partial', fields: ['config.http.receive_buffer_bytes'], notes: 'Buffer handling differs' }] } } } } as ScriptDefinition
 const container = document.createElement('div'); const root = createRoot(container); const applied = vi.fn()
 const button = (label: string) => [...container.querySelectorAll('button')].find(b => b.textContent === label)!
 try {
  await act(async () => root.render(<ImportSettingsProvider script={script} disabled={false} onBusyChange={() => {}} onApplied={applied}><ImportIssueRuntimeEditor script={script} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.textContent).toContain('Buffer handling differs')
  expect(button('Edit Transport & connections here').compareDocumentPosition(container.querySelector('table')!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  await act(async () => button('Edit Transport & connections here').click())
  const input = container.querySelector('input')!
  const change = async (value: string) => act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value); input.dispatchEvent(new Event('input', { bubbles: true })) })
  await change('200')
  await act(async () => button('Preview Transport & connections changes').click())
  expect(settingsCalls()).toEqual([])
  expect(container.querySelector('[aria-label="Transport & connections change preview"]')?.textContent).toContain('100 → 200')
  await change('300')
  expect(button('Apply Transport & connections changes')).toBeUndefined()
  await act(async () => button('Preview Transport & connections changes').click())
  mock.request.mockResolvedValue({ script, findings: [], readiness: {}, secret_binding_requirements: [] })
  await act(async () => button('Apply Transport & connections changes').click())
  expect(JSON.parse(settingsCalls()[0][1].body).changes).toEqual([{ path: 'config.http.receive_buffer_bytes', value: 300 }])
  expect(applied).toHaveBeenCalledOnce()
 } finally { await act(async () => root.unmount()); mock.request.mockReset() }
})

it('previews a device list change without a udid or its mask', async () => {
 const row = { status: 'partial', parity_id: 'devices', fields: ['config.appium.devices'] }
 const script = { name: 'Draft', version: '1', protocol: 'appium', config: { base_url: '', appium: { devices: [{ udid: '[REDACTED:a1b2c3]' }, { udid: 'R5CT20ABCDE' }] } }, actions: [], metadata: { import: { preserved: { runtime_files: { 'default.cfg': { Mobile: { Devices: '2' } } }, runtime_setting_dispositions: { 'default.cfg': { Mobile: { Devices: row } } }, runtime_settings_parity: [{ id: 'devices', area: 'Mobile', concept: 'Devices', status: 'partial', fields: row.fields, notes: 'Devices differ' }] } } } } as unknown as ScriptDefinition
 const container = document.createElement('div'); const root = createRoot(container)
 const button = (label: RegExp) => [...container.querySelectorAll('button')].find(b => label.test(b.getAttribute('aria-label') ?? b.textContent ?? ''))!
 try {
  await act(async () => root.render(<ImportSettingsProvider script={script} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={script} migrationPending={false} /></ImportSettingsProvider>))
  await act(async () => button(/^Edit .* here$/).click())
  await act(async () => button(/^Remove Device 2$/).click())
  await act(async () => button(/^Preview .* changes$/).click())
  const preview = container.querySelector('[aria-label$="change preview"]')
  expect(preview?.textContent).toContain('1. device a1b2c3 (kept); 2. udid set → 1. device a1b2c3 (kept)')
  expect(preview?.textContent).not.toMatch(/REDACTED|R5CT/)
 } finally { await act(async () => root.unmount()) }
})

const httpVersionDraft = (): ScriptDefinition => ({ name: 'Draft', version: '1', protocol: 'http', config: { base_url: 'https://example.test', http: { version: '1.1' } }, actions: [], metadata: { import: { preserved: { runtime_files: { 'default.cfg': { HTTP: { EnableHTTP2: '0' } } }, runtime_setting_dispositions: { 'default.cfg': { HTTP: { EnableHTTP2: { status: 'partial', parity_id: 'version', fields: ['config.http.version'] } } } }, runtime_settings_parity: [{ id: 'version', area: 'HTTP', concept: 'HTTP version', status: 'partial', fields: ['config.http.version'], notes: 'Version negotiation differs' }] } } } } as ScriptDefinition)

it('offers the served field options, as the Runtime tab does', async () => {
 const draft = httpVersionDraft()
 mock.request.mockImplementation(async (endpoint: string) => {
  if (endpoint.startsWith(FIELDS_ENDPOINT)) return { fields: [{ path: 'config.http.version', category: 'HTTP', group: 'transport_connections', type: 'select', options: ['1.1', '2', 'auto+h3', '3', '4'] }] }
  throw new Error(`unexpected ${endpoint}`)
 })
 const container = document.createElement('div'); const root = createRoot(container)
 try {
  await act(async () => root.render(<ImportSettingsProvider script={draft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={draft} migrationPending={false} /></ImportSettingsProvider>))
  expect(mock.request).toHaveBeenCalledWith(`${FIELDS_ENDPOINT}?protocol=http`)
  await act(async () => [...container.querySelectorAll('button')].find(b => b.textContent === 'Edit Transport & connections here')!.click())
  const options = [...container.querySelectorAll<HTMLOptionElement>('select option')].map(option => option.value)
  expect(options).toContain('4')
 } finally { await act(async () => root.unmount()) }
})

it('applies the chosen TLS range from the TLS-only editor', async () => {
 const draft: ScriptDefinition = { name: 'Draft', version: '1', protocol: 'http', config: { base_url: 'https://example.test' }, actions: [] }
 mock.request.mockImplementation(async (endpoint: string) => {
  if (endpoint.startsWith(FIELDS_ENDPOINT)) throw new Error('offline')
  return { script: draft, findings: [], readiness: {}, secret_binding_requirements: [] }
 })
 const container = document.createElement('div'); const root = createRoot(container); const applied = vi.fn()
 const button = (label: string) => [...container.querySelectorAll('button')].find(b => b.textContent === label)!
 const choose = async (select: HTMLSelectElement, value: string) => act(async () => { select.value = value; select.dispatchEvent(new Event('change', { bubbles: true })) })
 try {
  await act(async () => root.render(<ImportSettingsProvider script={draft} disabled={false} onBusyChange={() => {}} onApplied={applied}><ImportIssueRuntimeEditor script={draft} migrationPending={false} tlsOnly /></ImportSettingsProvider>))
  await act(async () => button('Edit Security, proxy & auth here').click())
  const [minimum, maximum] = [...container.querySelectorAll<HTMLSelectElement>('select')]
  await choose(minimum, '1.2')
  await choose(maximum, '1.3')
  await act(async () => button('Preview Security, proxy & auth changes').click())
  await act(async () => button('Apply Security, proxy & auth changes').click())
  const [endpoint, init] = settingsCalls()[0]
  expect(endpoint).toBe('/scripts/import/settings')
  expect(JSON.parse(init.body)).toMatchObject({ category: 'security_proxy_auth', changes: [{ path: 'config.http.tls.min_version', value: '1.2' }, { path: 'config.http.tls.max_version', value: '1.3' }] })
  expect(applied).toHaveBeenCalledOnce()
 } finally { await act(async () => root.unmount()) }
})
