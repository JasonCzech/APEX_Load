// @vitest-environment jsdom
import { act, useState, type ReactElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import type { HTTPTransportTabId, RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import { ScriptRuntimeSettingsView } from './ScriptRuntimeSettingsView'
import { ARRIVAL_BURSTINESS_HELP } from './runtime-settings/scenarioOverrideOptions'
import type { DebugRuntimeContext } from './RuntimeContextSummary'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

// The Author view shows what the run uses: unset settings stay empty (or
// Default) with the engine default beside them, and clearing a field unsets it.

let latest: ScriptDefinition

function AuthorView({ script: initial, baseline, debugContext }: { script: ScriptDefinition; baseline?: ScriptConfig; debugContext?: DebugRuntimeContext }) {
  const [script, setScript] = useState(initial)
  const [section, setSection] = useState<RuntimeSettingsSectionId>('script_config')
  const [httpTab, setHttpTab] = useState<HTTPTransportTabId>('request_defaults')
  latest = script
  return (
    <ScriptRuntimeSettingsView
      hideSave
      script={script}
      baselineConfig={baseline}
      debugContext={debugContext}
      activeSection={section}
      onSelectSection={setSection}
      activeHTTPTransportTab={httpTab}
      onSelectHTTPTransportTab={setHttpTab}
      onUpdateScript={update => setScript(update)}
    />
  )
}

function script(protocol: string, config: Partial<ScriptConfig> = {}): ScriptDefinition {
  return { name: `${protocol} script`, version: '1.0.0', protocol, config: { base_url: 'https://x.test', ...config } as ScriptConfig, actions: [] }
}

describe('ScriptRuntimeSettingsView in Author', () => {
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

  const render = (element: ReactElement) => act(() => root.render(element))
  const pill = (groupId: string) => act(() => {
    container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${groupId}"]`)!.click()
  })
  const control = <T extends HTMLElement>(path: string, selector = 'input, select') =>
    container.querySelector<T>(selector.split(',').map(part => `[data-catalog-path="${path}"] ${part.trim()}`).join(', '))
  const setValue = (element: HTMLInputElement | HTMLSelectElement | null, value: string) => {
    if (!element) throw new Error('control not found')
    act(() => {
      const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
      Object.getOwnPropertyDescriptor(prototype, 'value')?.set?.call(element, value)
      element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
    })
  }

  it('reads as Author settings with no provenance legend when the editor passes the debug options', () => {
    const debugContext: DebugRuntimeContext = { ignoreThinkTime: false, logLevel: 'standard', breakOnFailure: false }
    render(<AuthorView script={script('http')} debugContext={debugContext} />)
    expect(container.querySelector('[data-runtime-editor-mode]')?.getAttribute('data-runtime-editor-mode')).toBe('author')
    expect(container.querySelector('[data-testid="runtime-editor-mode-badge"]')?.textContent).toBe('Author VUsers runtime settings')
    expect(container.querySelector('[data-testid="runtime-settings-provenance-legend"]')).toBeNull()
  })

  it('counts a browser script edit on the Playwright tab as modified, so Modified only keeps it', () => {
    const config = { browser: { engine: 'chromium', headless: true } } as Partial<ScriptConfig>
    render(<AuthorView script={script('browser', config)} baseline={script('browser', config).config} />)
    pill('protocol_behavior_session')
    const headless = control<HTMLInputElement>('config.browser.headless', 'input')!
    act(() => headless.click())
    expect(latest.config.browser?.headless).toBe(false)
    const modifiedOnly = Array.from(container.querySelectorAll<HTMLLabelElement>('label')).find(label => label.textContent === 'Modified only')!.querySelector('input')!
    act(() => modifiedOnly.click())
    expect(container.querySelector('[data-testid="runtime-settings-group-filtered"]')).toBeNull()
    expect(container.querySelector('#http-transport-panel-browser')).toBeTruthy()
  })

  it('shows a timing issue in the sub-section it is about and counts it only on that group', () => {
    render(<AuthorView script={script('http', { pacing: { type: 'random_delay', min_delay_ms: 5000, max_delay_ms: 1000 } })} />)
    pill('run_logic_pacing')
    expect(container.querySelector('#runtime-settings-active-heading')?.textContent).toBe('Run logic & pacing · 1 timing issue')
    expect(container.querySelector('[data-testid="runtime-timing-issues-pacing"]')?.textContent).toBe('Maximum pacing delay must be at least the minimum delay.')
    expect(container.querySelector('[data-runtime-section="pacing"] [data-testid="runtime-timing-issues-pacing"]')).toBeTruthy()
    expect(container.querySelector('[data-testid="runtime-timing-issues-runlogic"]')).toBeNull()
    pill('think_time')
    expect(container.querySelector('#runtime-settings-active-heading')?.textContent).toBe('Think time')
    expect(container.querySelector('.runtime-timing-issues')).toBeNull()
  })

  it('says burstiness below 1 is burstier, as the engine reads it', () => {
    render(<AuthorView script={script('http', { run_logic: { workload_model: 'open' }, pacing: { type: 'tps', tps: 5, arrival_process: 'gamma', burstiness: 0.5 } as ScriptConfig['pacing'] })} />)
    pill('run_logic_pacing')
    expect(container.querySelector('[data-catalog-path="config.pacing.burstiness"] small')?.textContent).toBe(ARRIVAL_BURSTINESS_HELP)
    expect(ARRIVAL_BURSTINESS_HELP).toContain('below 1 make arrivals burstier')
  })

  it('shows unset HTTP connection settings empty with the engine default, and clears them to unset', () => {
    render(<AuthorView script={script('http', { http: { max_conns_per_host: 50, keep_alive: false, max_redirects: 3, tls: { min_version: '1.3' } } })} />)
    pill('transport_connections')
    const maxConns = control<HTMLInputElement>('config.http.max_conns_per_host')!
    expect(maxConns.value).toBe('50')
    setValue(maxConns, '')
    expect(latest.config.http?.max_conns_per_host).toBeUndefined()
    expect(control<HTMLInputElement>('config.http.max_conns_per_host')!.value).toBe('')
    expect(control<HTMLInputElement>('config.http.max_conns_per_host')!.placeholder).toBe('Default: 100')
    setValue(control<HTMLInputElement>('config.http.max_conns_per_host'), '250')
    expect(latest.config.http?.max_conns_per_host).toBe(250)
    expect(control<HTMLInputElement>('config.http.max_idle_conns')!.placeholder).toBe('Default: 4')
    setValue(control<HTMLInputElement>('config.http.max_redirects'), '')
    expect(latest.config.http?.max_redirects).toBeUndefined()
    const keepAlive = control<HTMLSelectElement>('config.http.keep_alive', 'select')!
    expect(keepAlive.value).toBe('false')
    setValue(keepAlive, '')
    expect(latest.config.http).not.toHaveProperty('keep_alive', false)
    expect(latest.config.http?.keep_alive).toBeUndefined()
    expect(control<HTMLSelectElement>('config.http.keep_alive', 'select')!.selectedOptions[0].textContent).toBe('Default (enabled)')
    pill('security_proxy_auth')
    const minTls = control<HTMLSelectElement>('config.http.tls.min_version', 'select')!
    setValue(minTls, '')
    expect(latest.config.http?.tls?.min_version).toBeUndefined()
    expect(control<HTMLSelectElement>('config.http.tls.min_version', 'select')!.selectedOptions[0].textContent).toBe('Default (TLS 1.2)')
  })

  it('names what an empty response buffer and match limit mean', () => {
    render(<AuthorView script={script('http', { http: {} })} />)
    pill('transport_connections')
    expect(control<HTMLInputElement>('config.http.receive_buffer_bytes')!.placeholder).toBe('Default (32 KB)')
    pill('protocol_behavior_session')
    expect(control<HTMLInputElement>('config.http.content_check_error_limit')!.placeholder).toBe('0 (no limit)')
    expect(control<HTMLInputElement>('config.http.max_meta_refresh')!.placeholder).toBe('0 (disabled)')
  })

  it('keeps a cleared WebSocket number empty instead of snapping back to its default', () => {
    render(<AuthorView script={script('websocket', { websocket: { callback_interval_ms: 800, max_message_size: 2048 } } as Partial<ScriptConfig>)} />)
    pill('protocol_behavior_session')
    const interval = control<HTMLInputElement>('config.websocket.callback_interval_ms')!
    setValue(interval, '')
    expect(latest.config.websocket?.callback_interval_ms).toBeUndefined()
    expect(control<HTMLInputElement>('config.websocket.callback_interval_ms')!.value).toBe('')
    expect(control<HTMLInputElement>('config.websocket.callback_interval_ms')!.placeholder).toBe('Default: 500 ms')
    setValue(control<HTMLInputElement>('config.websocket.callback_interval_ms'), '250')
    expect(latest.config.websocket?.callback_interval_ms).toBe(250)
    pill('transport_connections')
    setValue(control<HTMLInputElement>('config.websocket.max_message_size'), '')
    expect(latest.config.websocket?.max_message_size).toBeUndefined()
    expect(control<HTMLInputElement>('config.websocket.max_message_size')!.placeholder).toBe('Default: 1048576 bytes')
  })

  it('shows unset database pool and row settings empty, not as values the run does not use', () => {
    render(<AuthorView script={script('database', { base_url: '', database: { driver: 'sqlite', dsn: ':memory:' } } as Partial<ScriptConfig>)} />)
    pill('transport_connections')
    const idle = control<HTMLInputElement>('config.database.max_idle_conns')!
    expect(idle.value).toBe('')
    expect(idle.placeholder).toBe('Driver default')
    setValue(idle, '5')
    expect(latest.config.database?.max_idle_conns).toBe(5)
    setValue(control<HTMLInputElement>('config.database.max_idle_conns'), '')
    expect(latest.config.database?.max_idle_conns).toBeUndefined()
    pill('protocol_behavior_session')
    const rows = control<HTMLInputElement>('config.database.max_rows')!
    expect(rows.value).toBe('')
    expect(rows.placeholder).toBe('Default: 100')
  })

  it('shows an unset Event Hubs authentication as auto-detect and can return to it', () => {
    render(<AuthorView script={script('eventhubs', { base_url: '', eventhubs: { namespace: 'ns.servicebus.windows.net' } } as Partial<ScriptConfig>)} />)
    pill('security_proxy_auth')
    const auth = () => control<HTMLSelectElement>('config.eventhubs.auth_type', 'select')!
    expect(auth().value).toBe('')
    expect(auth().selectedOptions[0].textContent).toBe('Auto-detect')
    setValue(auth(), 'connection_string')
    expect(latest.config.eventhubs?.auth_type).toBe('connection_string')
    expect(Array.from(auth().options).map(option => option.value)).toContain('')
    setValue(auth(), '')
    expect(latest.config.eventhubs?.auth_type).toBeUndefined()
  })

  it('shows an unset browser cache, download policy and viewport as the engine defaults', () => {
    render(<AuthorView script={script('browser', { browser: { engine: 'chromium' } })} />)
    pill('protocol_behavior_session')
    expect(control<HTMLSelectElement>('config.browser.cache_enabled', 'select')!.selectedOptions[0].textContent).toBe('Default (enabled)')
    expect(control<HTMLSelectElement>('config.browser.cache_content_urls', 'select')!.selectedOptions[0].textContent).toBe('Default (enabled)')
    const download = control<HTMLSelectElement>('config.browser.download_resources', 'select')!
    expect(download.value).toBe('')
    expect(download.selectedOptions[0].textContent).toBe('Default (all non-HTML resources)')
    setValue(control<HTMLSelectElement>('config.browser.cache_enabled', 'select'), 'false')
    expect(latest.config.browser?.cache_enabled).toBe(false)
    setValue(control<HTMLSelectElement>('config.browser.cache_enabled', 'select'), '')
    expect(latest.config.browser?.cache_enabled).toBeUndefined()
    pill('target_identity')
    expect(control<HTMLInputElement>('config.browser.viewport.width')!.placeholder).toBe('Default: 1440')
    expect(control<HTMLInputElement>('config.browser.viewport.height')!.placeholder).toBe('Default: 900')
  })

  it('offers the HAR SLA threshold and warns while On SLA breach has none', () => {
    render(<AuthorView script={script('browser', { browser: { engine: 'chromium', har_capture: 'on_sla_breach' } })} />)
    pill('errors_logging_diagnostics')
    expect(container.querySelector('[data-testid="browser-har-sla-threshold-missing"]')).toBeTruthy()
    setValue(control<HTMLInputElement>('config.browser.har_sla_threshold_ms'), '1500')
    expect(latest.config.browser?.har_sla_threshold_ms).toBe(1500)
    expect(container.querySelector('[data-testid="browser-har-sla-threshold-missing"]')).toBeNull()
  })

  it('shows the operator-owned Java VUser runner settings read-only with why', () => {
    render(<AuthorView script={script('java_vuser', { base_url: '', java_vuser: { enabled: true, runner_command: '/opt/java/bin/java', max_processes: 8 } } as Partial<ScriptConfig>)} />)
    pill('protocol_behavior_session')
    for (const path of ['enabled', 'runner_command', 'harness_jar', 'work_dir']) {
      const row = container.querySelector(`[data-catalog-path="config.java_vuser.${path}"]`)
      expect(row, path).toBeTruthy()
      expect(row?.querySelector('input, select, textarea'), path).toBeNull()
    }
    expect(container.querySelector('[data-catalog-path="config.java_vuser.runner_command"] dd')?.textContent).toBe('/opt/java/bin/java')
    expect(container.querySelector('[data-catalog-path="config.java_vuser.harness_jar"] dd')?.textContent).toBe('Not set')
    expect(container.textContent).toContain('Replay does not read the script')
    pill('transport_connections')
    expect(container.querySelector('[data-catalog-path="config.java_vuser.max_processes"] dd')?.textContent).toBe('8')
    expect(container.querySelector('[data-catalog-path="config.java_vuser.max_processes"] input')).toBeNull()
  })
})
