// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const apiMock = { getScript: vi.fn() }
vi.mock('../hooks/useApi', () => ({ useApi: () => apiMock }))

import NewTestReadiness from './NewTestReadiness'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const scripts: Record<string, object> = {
  shop: { script: { name: 'Shop', version: '1', protocol: 'browser', config: { browser: { capture_document_metrics: false } }, actions: [] } },
  search: { script: { name: 'Search', version: '1', protocol: 'browser', config: { browser: { capture_document_metrics: true } }, actions: [] } },
  api: { script: { name: 'API', version: '1', protocol: 'http', config: {}, actions: [] } },
}

describe('NewTestReadiness browser evidence', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    apiMock.getScript.mockImplementation(async (id: string) => scripts[id])
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  const render = async (groups: { name: string; script_id: string }[], summary = false) => {
    await act(async () => {
      root.render(<NewTestReadiness projectId="p" summary={summary} scenario={{ id: 's', updated_at: '', data_pools: [],
        scripts: groups.map((group, order) => ({ ...group, order, vusers: 1 })) }} />)
    })
  }

  it('names the browser groups that will capture no page timings', async () => {
    await render([{ name: 'Shop', script_id: 'shop' }, { name: 'Search', script_id: 'search' }, { name: 'API', script_id: 'api' }], true)
    expect(container.querySelector('summary small')?.textContent).toContain('1 browser group without page timings')
    expect(container.textContent).toContain('Shop captures no page timings or Web Vitals')
    expect(container.textContent).toContain("Turn them on in the script's Runtime settings › Errors, logging & diagnostics.")
  })

  it('says where each group\'s browser settings come from', async () => {
    await act(async () => {
      root.render(<NewTestReadiness projectId="p" scenario={{ id: 's', updated_at: '', data_pools: [], runtime_settings: { browser_config: { headless: true } },
        scripts: [
          { order: 0, name: 'Shop', script_id: 'shop', vusers: 1 },
          { order: 1, name: 'Search', script_id: 'search', vusers: 1, runtime_settings: { browser_config: { headless: true } } },
        ] }} />)
    })
    expect(container.textContent).toContain("Turn them on in the scenario's runtime defaults, whose browser settings replace the scripts' (Shop); in the group's runtime settings, whose browser settings replace the script's (Search).")
  })

  it('says every browser group captures them, and says nothing for a run without browser groups', async () => {
    await render([{ name: 'Search', script_id: 'search' }])
    expect(container.textContent).toContain('Page timings and Web Vitals are captured for every browser group.')
    await render([{ name: 'API', script_id: 'api' }])
    expect(container.textContent).not.toContain('Browser evidence')
  })

  it('names the configured inputs step label in data requirements and shows Loading while scripts load', async () => {
    let resolveScript!: (value: object) => void
    apiMock.getScript.mockImplementationOnce(() => new Promise(resolve => { resolveScript = resolve }))

    await act(async () => {
      root.render(<NewTestReadiness projectId="p" summary inputsStepLabel="Test data and parameters" scenario={{ id: 's', updated_at: '',
        data_pools: [{ alias: 'accounts', pool_id: 'pool-1', access_mode: 'read_only', selection_strategy: 'sequential' }],
        scripts: [{ order: 0, name: 'API', script_id: 'api', vusers: 1 }] }} />)
    })

    expect(container.textContent).toContain('Loading script targets and assertions…')
    expect(container.textContent).toContain('Open Test data and parameters to see what each group reads')

    await act(async () => {
      resolveScript(scripts.api)
    })
  })

  it('refetches cached script details inside ScenarioScriptDetailsProvider when group script_version bumps', async () => {
    const { ScenarioScriptDetailsProvider } = await import('./useScenarioScriptDetails')
    apiMock.getScript
      .mockResolvedValueOnce({ script: { name: 'Shop', version: '1', protocol: 'browser', config: { browser: { capture_document_metrics: false } }, actions: [] } })
      .mockResolvedValueOnce({ script: { name: 'Shop', version: '2', protocol: 'browser', config: { browser: { capture_document_metrics: true } }, actions: [] } })

    await act(async () => {
      root.render(
        <ScenarioScriptDetailsProvider>
          <NewTestReadiness projectId="p" scenario={{ id: 's', updated_at: '', data_pools: [], scripts: [{ order: 0, name: 'Shop', script_id: 'shop', script_version: '1', vusers: 1 }] }} />
        </ScenarioScriptDetailsProvider>,
      )
    })
    expect(container.textContent).toContain('captures no page timings')

    await act(async () => {
      root.render(
        <ScenarioScriptDetailsProvider>
          <NewTestReadiness projectId="p" scenario={{ id: 's', updated_at: '', data_pools: [], scripts: [{ order: 0, name: 'Shop', script_id: 'shop', script_version: '2', vusers: 1 }] }} />
        </ScenarioScriptDetailsProvider>,
      )
    })
    expect(apiMock.getScript).toHaveBeenCalledTimes(2)
    expect(container.textContent).toContain('Page timings and Web Vitals are captured for every browser group.')
  })

  it('uses pre-supplied scripts prop without refetching via getScript', async () => {
    const { ScenarioScriptDetailsProvider } = await import('./useScenarioScriptDetails')
    apiMock.getScript.mockClear()

    await act(async () => {
      root.render(
        <ScenarioScriptDetailsProvider>
          <NewTestReadiness
            projectId="p"
            scripts={[{
              id: 'shop',
              name: 'Shop',
              protocol: 'browser',
              version: '1.0.0',
              created_at: '',
              script: {
                name: 'Shop',
                version: '1.0.0',
                protocol: 'browser',
                config: { base_url: '', browser: { capture_document_metrics: true } },
                actions: [],
              },
            }]}
            scenario={{ id: 's', updated_at: '', data_pools: [], scripts: [{ order: 0, name: 'Shop', script_id: 'shop', script_version: '1', vusers: 1 }] }}
          />
        </ScenarioScriptDetailsProvider>,
      )
    })

    expect(apiMock.getScript).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Page timings and Web Vitals are captured for every browser group.')

    apiMock.getScript.mockResolvedValueOnce({
      script: { name: 'Shop', version: '2.0.0', protocol: 'browser', config: { browser: { capture_document_metrics: false } }, actions: [] },
    })
    const refreshBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.includes('Refresh review'))!
    expect(refreshBtn).toBeTruthy()
    await act(async () => {
      refreshBtn.click()
    })
    expect(apiMock.getScript).toHaveBeenCalledTimes(1)
    expect(apiMock.getScript).toHaveBeenCalledWith('shop')
    expect(container.textContent).toContain('captures no page timings')
  })
})
