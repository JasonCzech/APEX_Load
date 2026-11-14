// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import { CategoryActions, ImportSettingsProvider, SettingValue } from './ImportSettingsContext'
import { readSetting, resetImportRuntimeFieldRequests } from './importRuntimeSettingsModel'

const mocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../hooks/apiClient', async importOriginal => ({ ...await importOriginal<typeof import('../hooks/apiClient')>(), request: mocks.request }))

const PATH = 'config.soap.ws_security.timestamp.ttl_seconds'
const draftWith = (timestamp?: { ttl_seconds?: number }): ScriptDefinition => ({
 name: 'Imported', version: '1.0', protocol: 'soap', actions: [],
 config: { base_url: 'https://example.test', soap: timestamp ? { ws_security: { timestamp } } : {} } as ScriptDefinition['config'],
 metadata: { import: { source: 'dsl', preserved: { server_import_attestation_v1: 'tok-1' } } },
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

const byLabel = <T extends Element>(label: string) => container.querySelector<T>(`[aria-label="${label}"]`)
const button = (text: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(item => item.textContent === text)
const typeInto = async (input: HTMLInputElement, value: string) => act(async () => {
 Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value)
 input.dispatchEvent(new Event('input', { bubbles: true }))
})
const sentChanges = () => JSON.parse(mocks.request.mock.calls[0][1].body).changes

function Field({ initial }: { initial: ScriptDefinition }) {
 const [draft, update] = useState(initial)
 return <ImportSettingsProvider script={draft} disabled={false} onApplied={result => update(result.script)} onBusyChange={vi.fn()}>
  <CategoryActions category="SOAP" />
  <SettingValue category="SOAP" path={PATH} label="Timestamp TTL" value={readSetting(draft, PATH)} type="int" />
 </ImportSettingsProvider>
}
const applied = (script: ScriptDefinition) => ({ script, findings: [], validation_issues: [], readiness: { replay_ready: false, promotion_ready: false }, secret_binding_requirements: [] })

describe('import review WS-Security timestamp', () => {
 it('reads whether the timestamp is sent, not just the TTL', async () => {
  await act(async () => root.render(<Field initial={draftWith({})} />))
  expect(container.textContent).toContain('Sent, 300 s TTL (default)')
  await act(async () => root.render(<Field key="none" initial={draftWith()} />))
  expect(container.textContent).toContain('Not sent')
 })

 it('turns an imported timestamp off by clearing the TTL', async () => {
  await act(async () => root.render(<Field initial={draftWith({ ttl_seconds: 120 })} />))
  await act(async () => button('Edit SOAP')!.click())
  const toggle = byLabel<HTMLInputElement>('Send WS-Security timestamp')!
  expect(toggle.checked).toBe(true)
  await act(async () => toggle.click())
  expect(byLabel('Timestamp TTL')).toBeNull()
  mocks.request.mockResolvedValueOnce(applied(draftWith()))
  await act(async () => button('Apply SOAP')!.click())
  expect(sentChanges()).toEqual([{ path: PATH, value: null }])
 })

 it('keeps the timestamp on with the default TTL when the TTL field is emptied', async () => {
  await act(async () => root.render(<Field initial={draftWith({ ttl_seconds: 120 })} />))
  await act(async () => button('Edit SOAP')!.click())
  await typeInto(byLabel<HTMLInputElement>('Timestamp TTL')!, '')
  expect(byLabel<HTMLInputElement>('Send WS-Security timestamp')!.checked).toBe(true)
  mocks.request.mockResolvedValueOnce(applied(draftWith({})))
  await act(async () => button('Apply SOAP')!.click())
  expect(sentChanges()).toEqual([{ path: PATH, value: 0 }])
 })

 it('turns a timestamp on for a draft without one and can reset to the imported state', async () => {
  await act(async () => root.render(<Field initial={draftWith()} />))
  await act(async () => button('Edit SOAP')!.click())
  expect(byLabel('Timestamp TTL')).toBeNull()
  await act(async () => byLabel<HTMLInputElement>('Send WS-Security timestamp')!.click())
  await typeInto(byLabel<HTMLInputElement>('Timestamp TTL')!, '60')
  mocks.request.mockResolvedValueOnce(applied(draftWith({ ttl_seconds: 60 })))
  await act(async () => button('Apply SOAP')!.click())
  expect(sentChanges()).toEqual([{ path: PATH, value: 60 }])
  await act(async () => button('Edit SOAP')!.click())
  await act(async () => byLabel<HTMLButtonElement>('Reset Timestamp TTL to imported value')!.click())
  expect(byLabel<HTMLInputElement>('Send WS-Security timestamp')!.checked).toBe(false)
 })
})
