// @vitest-environment jsdom

import { act, type ReactElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import type { ScriptConfig } from '../../types/scripts'
import { EffectiveRuntimeSettingsView } from './EffectiveRuntimeSettingsView'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('EffectiveRuntimeSettingsView', () => {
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

  const render = async (element: ReactElement) => {
    await act(async () => root.render(element))
  }

  const entry = (group: string, path: string) =>
    container.querySelector(`[data-group-name="${group}"] [data-runtime-path="${path}"]`)

  it('groups each group by the canonical labels with a provenance badge per value', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[
          { name: 'Orders', protocol: 'soap', row: { soap: { version: '1.2', ws_security: { username_token: { password: '[REDACTED]' } } }, override_fields: ['soap.version', 'soap.ws_security.username_token.password'] } },
          { name: 'Browse', protocol: 'http', scriptConfig: { http: { tls: { max_version: '1.3' } } } as ScriptConfig },
        ]}
        scenarioRow={{ base_url: 'https://shop.example.test', env: { HOST: '{{secret.SHOP_HOST}}' } }}
      />,
    )

    const orders = container.querySelector('[data-group-name="Orders"]')
    expect(orders).toBeTruthy()
    if (!orders) return
    expect(orders.textContent).toContain('Orders · Web services (SOAP)')
    const categoryHeadings = (scope: Element) => Array.from(scope.querySelectorAll('[data-canonical-group] > h6')).map(heading => heading.firstChild?.textContent)
    expect(categoryHeadings(orders)).toEqual(['Security, proxy & auth', 'Protocol behavior & session'])
    expect(entry('Orders', 'soap.version')?.textContent).toBe('SOAP protocol versionSOAP 1.2Group override')
    // The scenario defaults both groups share read once, above the groups.
    const shared = container.querySelector('[data-testid="effective-runtime-shared"]')
    expect(shared).toBeTruthy()
    if (!shared) return
    expect(categoryHeadings(shared)).toEqual(['Target & identity', 'Other runtime settings'])
    expect(shared.querySelector('[data-runtime-path="base_url"]')?.getAttribute('data-provenance')).toBe('scenario_default')
    expect(shared.querySelector('[data-runtime-path="base_url"]')?.textContent).toContain('Scenario default')
    expect(container.querySelectorAll('[data-runtime-path="base_url"]')).toHaveLength(1)
    expect(entry('Browse', 'http.tls.max_version')?.textContent).toBe('Maximum TLS version1.3Script value')
    expect(container.textContent).toContain("Settings not listed here run with the script's own values.")
  })

  it('names the run row on a run surface and the continue-on-error policy as a default', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[
          { name: 'Orders', protocol: 'http', scriptConfig: {} as ScriptConfig },
          { name: 'Browse', protocol: 'http', scriptConfig: {} as ScriptConfig },
        ]}
        scenarioRow={{ base_url: 'https://shop.example.test' }}
        scenarioRowLabel="Run default"
      />,
    )
    const shared = container.querySelector('[data-testid="effective-runtime-shared"]')!
    expect(shared.textContent).toContain('Run defaults for every group')
    expect(shared.querySelector('[data-runtime-path="base_url"] .runtime-field-provenance')?.textContent).toBe('Run default')
    // Nobody set continue on error: the policy turns it on, which no row states.
    const policy = entry('Orders', 'error_handling.continue_on_error')
    expect(policy?.getAttribute('data-provenance')).toBe('engine_default')
    expect(policy?.querySelector('.runtime-field-provenance')?.textContent).toBe('Default')
    expect(container.textContent).not.toContain('Scenario default')
  })

  it('names a run-level row Run default and lists every setting on request without claiming a source the run did not record', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[{ name: 'Orders', protocol: 'http', row: { http: { request_timeout_ms: 5000 }, override_fields: ['http.request_timeout_ms'] } }]}
        scenarioRow={{ base_url: 'https://shop.example.test' }}
        showGroupNames={false}
        scenarioRowLabel="Run default"
        showAllToggle
      />,
    )
    const baseURL = container.querySelector('[data-runtime-path="base_url"]')
    expect(baseURL?.textContent).toContain('Run default')
    expect(baseURL?.textContent).not.toContain('Scenario default')
    expect(container.querySelector('[data-runtime-path="http.connect_timeout_ms"]')).toBeNull()
    expect(container.textContent).toContain('choose Show every setting to list the rest')

    const toggle = container.querySelector<HTMLInputElement>('[data-testid="effective-runtime-show-all"]')!
    expect(toggle.closest('label')?.textContent).toBe('Show every setting')
    await act(async () => toggle.click())
    // The run recorded no script values: the row says so, names the engine default it
    // falls back to, and carries no source badge rather than claiming "Script value".
    const connect = container.querySelector('[data-runtime-path="http.connect_timeout_ms"]')
    expect(connect?.textContent).toContain('Not recorded for this run; engine default 30000 ms (30 s)')
    expect(connect?.hasAttribute('data-provenance')).toBe(false)
    expect(connect?.textContent).not.toContain('Script value')
    expect(container.querySelector('[data-testid="effective-runtime-unrecorded-note"]')?.textContent).toContain("ran with the script's value, or with the engine default")
    // Overridden settings keep their own value and source; nothing is listed twice.
    expect(container.querySelectorAll('[data-runtime-path="http.request_timeout_ms"]')).toHaveLength(1)
    expect(container.querySelector('[data-runtime-path="http.request_timeout_ms"]')?.textContent).toContain('Group override')
    // Settings of other protocols are not listed for an HTTP group.
    expect(container.querySelector('[data-runtime-path="kafka.brokers"]')).toBeNull()
  })

  it('lists the HTTP settings for every HTTP spelling when showing every setting', async () => {
    for (const protocol of ['http/2', 'HTTP/1.1', 'http/3', 'https']) {
      await render(
        <EffectiveRuntimeSettingsView key={protocol} groups={[{ name: 'Orders', protocol, scriptConfig: {} as ScriptConfig }]} showGroupNames={false} showAllToggle />,
      )
      await act(async () => container.querySelector<HTMLInputElement>('[data-testid="effective-runtime-show-all"]')!.click())
      expect(container.querySelector('[data-runtime-path="http.connect_timeout_ms"]'), protocol).not.toBeNull()
      expect(container.querySelector('[data-runtime-path="http.proxy_mode"]'), protocol).not.toBeNull()
      expect(container.querySelector('[data-runtime-path="kafka.brokers"]'), protocol).toBeNull()
    }
  })

  it('keeps HTTP transport, proxy and TLS overrides out of a browser group in both halves of the view', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[{ name: 'Shop', protocol: 'browser', scriptConfig: {} as ScriptConfig }]}
        scenarioRow={{ http: { request_timeout_ms: 45000, proxy_mode: 'custom', tls: { min_version: '1.2' }, http_errors_as_warnings: true }, override_fields: ['http.request_timeout_ms', 'http.proxy_mode', 'http.tls.min_version', 'http.http_errors_as_warnings'] }}
        showGroupNames={false}
        scenarioRowLabel="Run default"
        showAllToggle
      />,
    )
    const hidden = ['http.request_timeout_ms', 'http.proxy_mode', 'http.tls.min_version']
    for (const path of hidden) expect(container.querySelector(`[data-runtime-path="${path}"]`), path).toBeNull()
    expect(container.querySelector('[data-runtime-path="http.http_errors_as_warnings"]')?.textContent).toContain('Run default')
    await act(async () => container.querySelector<HTMLInputElement>('[data-testid="effective-runtime-show-all"]')!.click())
    for (const path of hidden) expect(container.querySelector(`[data-runtime-path="${path}"]`), path).toBeNull()
  })

  it('never renders the "[REDACTED]" mask as a value and shows secret references as references', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[{ name: 'Orders', row: { soap: { ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]' } } } } }]}
        scenarioRow={{ env: { HOST: '{{secret.SHOP_HOST}}' }, http: { proxy: { url: 'http://[REDACTED]:[REDACTED]@proxy.example.test:8080' } } }}
      />,
    )

    expect(container.textContent).not.toContain('[REDACTED]')
    expect(entry('Orders', 'soap.ws_security.username_token.password')?.textContent).toContain('Stored secret (hidden)')
    const reference = entry('Orders', 'env.HOST')
    expect(reference?.querySelector('.secret-reference code')?.textContent).toBe('{{secret.SHOP_HOST}}')
    expect(entry('Orders', 'http.proxy.url')?.textContent).toContain('http://***@proxy.example.test:8080')
  })

  it('collapses a group with no override of its own and counts each group overrides', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[
          { name: 'Orders', row: { log: { level: 'debug' }, override_fields: ['log.level'] } },
          { name: 'Browse' },
          { name: 'Search' },
        ]}
        scenarioRow={{ base_url: 'https://shop.example.test' }}
      />,
    )
    const group = (name: string) => container.querySelector<HTMLDetailsElement>(`details[data-group-name="${name}"]`)
    expect(group('Orders')?.open).toBe(true)
    expect(group('Browse')?.open).toBe(false)
    expect(group('Browse')?.querySelector('[data-testid="effective-runtime-override-count"]')?.textContent).toBe('0 group overrides')
    expect(group('Orders')?.querySelector('[data-testid="effective-runtime-override-count"]')?.textContent).toBe('1 group override')
    expect(container.querySelectorAll('[data-runtime-path="base_url"]')).toHaveLength(1)
  })

  it('leaves out the paths the surface shows elsewhere and says when nothing else is set', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[{ name: 'Api', protocol: 'http', row: { log: { level: 'debug' }, override_fields: ['log.level'] } }]}
        showGroupNames={false}
        omitPaths={['log.level']}
      />,
    )
    expect(container.querySelector('[data-runtime-path="log.level"]')).toBeNull()
    expect(container.textContent).toContain('No runtime settings beyond the ones above.')
    expect(container.textContent).not.toContain('No group or scenario runtime overrides')
  })

  it('titles finished-run overrides apart from a summary that knows the script', async () => {
    await render(<EffectiveRuntimeSettingsView groups={[{ name: 'Run', row: { base_url: 'https://a.example.test' } }]} />)
    expect(container.querySelector('h4')?.textContent).toBe('Runtime overrides')
    await render(<EffectiveRuntimeSettingsView groups={[{ name: 'Queued', scriptConfig: { base_url: 'https://a.example.test' } as ScriptConfig }]} />)
    expect(container.querySelector('h4')?.textContent).toBe('Effective runtime settings')
  })

  it('follows the given heading level and labels each category with its group', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[{ name: 'Orders', row: { base_url: 'https://a.example.test', log: { level: 'debug' }, override_fields: ['base_url', 'log.level'] } }]}
        showGroupNames={false}
        headingLevel={3}
      />,
    )
    expect(container.querySelector('h3')?.textContent).toBe('Runtime overrides')
    expect(container.querySelector('h5, h6')).toBeNull()
    expect(container.querySelector('[role="region"], section')).toBeNull()
    const categories = Array.from(container.querySelectorAll('[data-canonical-group]'))
    expect(categories.length).toBe(2)
    for (const category of categories) {
      expect(category.getAttribute('role')).toBe('group')
      const heading = document.getElementById(category.getAttribute('aria-labelledby') ?? '')
      expect(heading?.tagName).toBe('H4')
      expect(heading?.textContent).toContain('(Orders)')
    }
  })

  it('says a group without overrides runs with its script settings', async () => {
    await render(<EffectiveRuntimeSettingsView groups={[{ name: 'Plain' }]} showGroupNames={false} />)
    expect(container.querySelector('.effective-runtime-group-name')).toBeNull()
    expect(container.textContent).toContain("No group or scenario runtime overrides. This group runs with its script's runtime settings.")
  })

  // A run-level row every group shares reads once, in the shared block; the
  // full list must not re-add it in each group with the script's value.
  const RUN_ROW = { http: { request_timeout_ms: 45000 }, override_fields: ['http.request_timeout_ms'] }
  const showAll = async () => act(async () => container.querySelector<HTMLInputElement>('[data-testid="effective-runtime-show-all"]')!.click())

  it('does not list a shared run-level override again with the script value when showing all settings', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[
          { name: 'Orders', protocol: 'http', scriptConfig: { http: { request_timeout_ms: 30000 } } as ScriptConfig },
          { name: 'Browse', protocol: 'http', scriptConfig: { http: { request_timeout_ms: 30000 } } as ScriptConfig },
        ]}
        scenarioRow={RUN_ROW}
        scenarioRowLabel="Run default"
        showAllToggle
      />,
    )
    const shared = container.querySelector('[data-testid="effective-runtime-shared"] [data-runtime-path="http.request_timeout_ms"]')
    expect(shared?.textContent).toContain('45000')
    await showAll()
    for (const group of ['Orders', 'Browse']) {
      expect(entry(group, 'http.request_timeout_ms'), group).toBeNull()
      // Other settings are still listed with the script's or the engine's value.
      expect(entry(group, 'http.connect_timeout_ms'), group).not.toBeNull()
    }
    expect(container.querySelectorAll('[data-runtime-path="http.request_timeout_ms"]')).toHaveLength(1)
  })

  it('does not say a shared run-level override was not recorded when showing every setting', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[{ name: 'Orders', protocol: 'http' }, { name: 'Browse', protocol: 'http' }]}
        scenarioRow={RUN_ROW}
        scenarioRowLabel="Run default"
        showAllToggle
      />,
    )
    await showAll()
    for (const group of ['Orders', 'Browse']) {
      expect(entry(group, 'http.request_timeout_ms'), group).toBeNull()
    }
    expect(container.querySelector('[data-testid="effective-runtime-shared"] [data-runtime-path="http.request_timeout_ms"]')?.textContent).toContain('45000')
  })

  it('shows a setting a row leaves unset in a section it replaces whole as that row\'s, not the script\'s', async () => {
    await render(
      <EffectiveRuntimeSettingsView
        groups={[{
          name: 'Orders',
          protocol: 'http',
          // A stored v1 row: its http section replaces the script's whole.
          row: { http: { request_timeout_ms: 45000 } },
          scriptConfig: { http: { request_timeout_ms: 30000, idle_timeout_ms: 7000 } } as ScriptConfig,
        }]}
        showGroupNames={false}
        showAllToggle
      />,
    )
    await showAll()
    const idle = container.querySelector('[data-runtime-path="http.idle_timeout_ms"]')
    expect(idle?.getAttribute('data-provenance')).toBe('group_override')
    expect(idle?.textContent).not.toContain('7000')
    expect(idle?.textContent).toContain('Not set; engine default 90000')
    expect(container.querySelector('[data-runtime-path="http.request_timeout_ms"]')?.textContent).toContain('45000')
  })
})
