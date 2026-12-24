// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import {
  AppiumRuntimeSection,
  DatabaseRuntimeSection,
  EventHubsRuntimeSection,
  GrpcRuntimeSection,
  JavaVuserRuntimeSection,
  NetworkRuntimeSection,
  WebSocketRuntimeSection,
} from './ScriptRuntimeSettingsNativeSections'
import type { RuntimeSettingsSectionProps } from './ScriptRuntimeSettingsProtocolSections'
import type { RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

function script(protocol: string, config: ScriptDefinition['config']): ScriptDefinition {
  return { name: 'Native', version: '1.0', protocol, config, actions: [] }
}

const SECTIONS: Array<[RuntimeSettingsSectionId, (props: RuntimeSettingsSectionProps) => React.ReactElement, ScriptDefinition]> = [
  ['eventhubs', EventHubsRuntimeSection, script('eventhubs', { base_url: '', eventhubs: { namespace: 'contoso.servicebus.windows.net', event_hub: 'orders' } })],
  ['websocket', WebSocketRuntimeSection, script('websocket', { base_url: 'wss://example.test', websocket: { reconnect: false } })],
  ['grpc', GrpcRuntimeSection, script('grpc', { base_url: 'grpc.example.test:443', grpc: { use_reflection: true } })],
  ['database', DatabaseRuntimeSection, script('database', { base_url: '', database: { driver: 'postgres', dsn_secret: 'DB_DSN' } })],
  ['network', NetworkRuntimeSection, script('network', { base_url: '', network: { subprotocol: 'smtp', host: 'mail.example.test' } })],
  ['appium', props => <AppiumRuntimeSection {...props} appUpload={{ uploading: '', error: '', upload: vi.fn() }} />, script('appium', { base_url: '', appium: { server_url: 'http://appium.example.test:4723' } })],
]

describe('Author native protocol runtime sections', () => {
  it.each(SECTIONS)('renders the %s section collapsed until it is the active section, and opens it on click', (section, Section, value) => {
    const onSelectSection = vi.fn()
    const props = { script: value, onSelectSection, onUpdateField: vi.fn() }
    act(() => root.render(<Section {...props} sectionIsActive={() => false} />))
    expect(container.querySelector('.settings-section')?.classList.contains('open')).toBe(false)
    expect(container.querySelector('.section-body')).toBeNull()
    act(() => container.querySelector<HTMLButtonElement>('.section-toggle')!.click())
    expect(onSelectSection).toHaveBeenCalledWith(section)

    act(() => root.render(<Section {...props} sectionIsActive={candidate => candidate === section} />))
    expect(container.querySelector('.settings-section')?.classList.contains('open')).toBe(true)
    expect(container.querySelector('.section-body')).toBeTruthy()
  })

  it('summarizes each section from the script it is given', () => {
    const summary = (Section: (props: RuntimeSettingsSectionProps) => React.ReactElement, value: ScriptDefinition) => {
      act(() => root.render(<Section script={value} sectionIsActive={() => false} onSelectSection={() => {}} onUpdateField={() => {}} />))
      return container.querySelector('.section-summary')?.textContent
    }
    expect(summary(EventHubsRuntimeSection, SECTIONS[0][2])).toBe('contoso.servicebus.windows.net · orders')
    expect(summary(EventHubsRuntimeSection, script('eventhubs', { base_url: '', eventhubs: { mock: true } }))).toBe('Mock broker')
    expect(summary(WebSocketRuntimeSection, SECTIONS[1][2])).toBe('Single connection')
    expect(summary(GrpcRuntimeSection, SECTIONS[2][2])).toBe('Reflection')
    expect(summary(DatabaseRuntimeSection, SECTIONS[3][2])).toBe('Secret-backed DSN')
  })

  it('writes an edit through onUpdateField, keeping the rest of the protocol block', () => {
    const onUpdateField = vi.fn()
    act(() => root.render(
      <EventHubsRuntimeSection script={SECTIONS[0][2]} sectionIsActive={() => true} onSelectSection={() => {}} onUpdateField={onUpdateField} />,
    ))
    const input = container.querySelector<HTMLInputElement>('input[placeholder="orders"]')!
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'payments')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onUpdateField).toHaveBeenCalledWith('config.eventhubs', expect.objectContaining({ namespace: 'contoso.servicebus.windows.net', event_hub: 'payments' }))
  })

  it('describes the Java VUser lifecycle from the script steps and writes the runner timeouts by path', () => {
    const onUpdateField = vi.fn()
    const java = (method: string) => ({
      ...script('java_vuser', { base_url: '', java_vuser: { jdk_selection: 'internal' } }),
      actions: [{ name: 'Run', type: 'java_vuser_run', target: '', params: { method } }],
    } as ScriptDefinition)
    act(() => root.render(<JavaVuserRuntimeSection script={java('action')} sectionIsActive={() => true} onSelectSection={() => {}} onUpdateField={onUpdateField} />))
    expect(container.textContent).toContain('keeps its own Actions instance')
    const startup = container.querySelector<HTMLInputElement>('input[aria-label="Java VUser startup timeout"]')!
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(startup, '5000')
      startup.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onUpdateField).toHaveBeenCalledWith('config.java_vuser.startup_timeout_ms', 5000)

    act(() => root.render(<JavaVuserRuntimeSection script={java('full_lifecycle')} sectionIsActive={() => true} onSelectSection={() => {}} onUpdateField={onUpdateField} />))
    expect(container.textContent).toContain('This legacy full_lifecycle script uses one-shot JVM execution')
  })
})
