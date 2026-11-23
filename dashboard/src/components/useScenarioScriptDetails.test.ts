// @vitest-environment jsdom
import { act, createElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { StoredScript } from '../types'
import {
  ScenarioScriptDetailsProvider,
  useScenarioScriptDetails,
  type ScenarioScriptDetailsResult,
  type ScenarioScriptRef,
} from './useScenarioScriptDetails'

const apiMock = { getScript: vi.fn() }
vi.mock('../hooks/useApi', () => ({ useApi: () => apiMock }))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function makeScript(id: string, version = '1', withBody = true): StoredScript {
  return {
    id,
    name: `Script ${id}`,
    protocol: 'http',
    version,
    created_at: '',
    ...(withBody ? { script: { name: `Script ${id}`, version, protocol: 'http', config: { base_url: 'https://example.test' }, actions: [] } } : {}),
  }
}

function Probe({
  refs,
  projectId,
  refresh,
  onResult,
}: {
  refs: ScenarioScriptRef[]
  projectId?: string
  refresh?: number
  onResult: (result: ScenarioScriptDetailsResult) => void
}) {
  const result = useScenarioScriptDetails(refs, { projectId, refresh })
  onResult(result)
  return createElement('div', {
    'data-loading': String(result.loading),
    'data-count': result.scripts.length,
    'data-unavailable': result.unavailable,
  })
}

describe('useScenarioScriptDetails', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    apiMock.getScript.mockReset()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('deduplicates repeated script IDs, reuses populated scripts, and caps concurrent fetches at 6', async () => {
    let active = 0
    let maxActive = 0
    const resolvers = new Map<string, (script: StoredScript) => void>()

    apiMock.getScript.mockImplementation((id: string) => {
      active++
      maxActive = Math.max(maxActive, active)
      return new Promise<StoredScript>((resolve) => {
        resolvers.set(id, (value) => {
          active--
          resolve(value)
        })
      })
    })

    const refs: ScenarioScriptRef[] = [
      { id: 'preloaded', version: '1', stored: makeScript('preloaded', '1', true) },
      ...Array.from({ length: 10 }, (_, idx) => ({ id: `s-${idx}`, version: '1' })),
      { id: 's-0', version: '1' },
      { id: 's-1', version: '1' },
    ]

    let latest!: ScenarioScriptDetailsResult
    await act(async () => {
      root.render(createElement(Probe, { refs, projectId: 'proj-1', onResult: (result) => { latest = result } }))
    })

    expect(latest.loading).toBe(true)
    expect(maxActive).toBe(6)
    expect(apiMock.getScript).toHaveBeenCalledTimes(6)
    expect(apiMock.getScript).not.toHaveBeenCalledWith('preloaded')

    while (resolvers.size > 0) {
      const entries = [...resolvers.entries()]
      resolvers.clear()
      await act(async () => {
        for (const [id, done] of entries) {
          done(makeScript(id, '1', true))
        }
      })
    }

    expect(apiMock.getScript).toHaveBeenCalledTimes(10)
    expect(latest.loading).toBe(false)
    expect(latest.unavailable).toBe(0)
    expect(latest.scriptsById.size).toBe(11)
  })

  it('shares cached details across consumers in the same ScenarioScriptDetailsProvider and invalidates on project change', async () => {
    apiMock.getScript.mockImplementation(async (id: string) => makeScript(id, '2', true))
    let secondResult!: ScenarioScriptDetailsResult

    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [{ id: 'checkout', version: '1' }], projectId: 'proj-a', onResult: () => {} }),
        ),
      )
    })
    expect(apiMock.getScript).toHaveBeenCalledTimes(1)

    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [{ id: 'checkout', version: '1' }], projectId: 'proj-a', onResult: () => {} }),
          createElement(Probe, { refs: [{ id: 'checkout' }], projectId: 'proj-a', onResult: (result) => { secondResult = result } }),
        ),
      )
    })
    expect(apiMock.getScript).toHaveBeenCalledTimes(1)
    expect(secondResult.loading).toBe(false)
    expect(secondResult.scriptsById.get('checkout')?.id).toBe('checkout')

    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [{ id: 'checkout' }], projectId: 'proj-b', onResult: (result) => { secondResult = result } }),
        ),
      )
    })
    expect(apiMock.getScript).toHaveBeenCalledTimes(2)
    expect(secondResult.loading).toBe(false)
  })

  it('ignores settled fetches after unmount and counts failed/bodyless scripts as unavailable', async () => {
    let resolvePending!: (script: StoredScript) => void
    apiMock.getScript
      .mockImplementationOnce(() => new Promise<StoredScript>((resolve) => { resolvePending = resolve }))
      .mockRejectedValueOnce(new Error('network down'))

    let latest!: ScenarioScriptDetailsResult
    await act(async () => {
      root.render(
        createElement(Probe, {
          refs: [{ id: 'slow' }, { id: 'broken' }],
          projectId: 'proj-1',
          onResult: (result) => { latest = result },
        }),
      )
    })
    expect(latest.loading).toBe(true)

    await act(async () => root.unmount())
    await act(async () => {
      resolvePending(makeScript('slow'))
    })

    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.getScript.mockReset()
    apiMock.getScript
      .mockResolvedValueOnce(makeScript('ok', '1', true))
      .mockResolvedValueOnce(makeScript('nobody', '1', false))
      .mockRejectedValueOnce(new Error('404'))

    await act(async () => {
      root.render(
        createElement(Probe, {
          refs: [{ id: 'ok' }, { id: 'nobody' }, { id: 'err' }],
          projectId: 'proj-1',
          onResult: (result) => { latest = result },
        }),
      )
    })

    expect(latest.loading).toBe(false)
    expect(latest.unavailable).toBe(2)
    expect(latest.scripts.map(script => script.id)).toEqual(['ok'])
  })

  it('refetches cached scripts when refresh increments', async () => {
    apiMock.getScript.mockResolvedValue(makeScript('checkout', '1', true))
    let latest!: ScenarioScriptDetailsResult

    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [{ id: 'checkout' }], projectId: 'proj-1', refresh: 0, onResult: (result) => { latest = result } }),
        ),
      )
    })
    expect(apiMock.getScript).toHaveBeenCalledTimes(1)
    expect(latest.loading).toBe(false)

    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [{ id: 'checkout' }], projectId: 'proj-1', refresh: 1, onResult: (result) => { latest = result } }),
        ),
      )
    })
    expect(apiMock.getScript).toHaveBeenCalledTimes(2)
    expect(latest.loading).toBe(false)
  })

  it('stays non-loading on empty refs during refresh and when interrupting a refresh with cached refs', async () => {
    let latest!: ScenarioScriptDetailsResult

    // 1) Empty refs with refresh > 0 never stalls in loading: true.
    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [], projectId: 'proj-1', refresh: 1, onResult: (result) => { latest = result } }),
        ),
      )
    })
    expect(latest.loading).toBe(false)
    expect(latest.scripts).toEqual([])

    // 2) Cache 's2', trigger refresh=1 on 's1' (pending), then switch refs to cached 's2'.
    apiMock.getScript.mockResolvedValueOnce(makeScript('s2', '1', true))
    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [{ id: 's2' }], projectId: 'proj-1', refresh: 1, onResult: (result) => { latest = result } }),
        ),
      )
    })
    expect(latest.loading).toBe(false)
    expect(latest.scripts.map(s => s.id)).toEqual(['s2'])

    let resolveSlow!: (value: StoredScript) => void
    apiMock.getScript.mockImplementationOnce(() => new Promise<StoredScript>((resolve) => { resolveSlow = resolve }))
    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [{ id: 's1' }], projectId: 'proj-1', refresh: 2, onResult: (result) => { latest = result } }),
        ),
      )
    })
    expect(latest.loading).toBe(true)

    // Interrupt pending refresh=2 on 's1' by switching to inline-cached 's2' (zero extra getScript needed)
    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, {
            refs: [{ id: 's2', stored: makeScript('s2', '1', true) }],
            projectId: 'proj-1',
            refresh: 2,
            onResult: (result) => { latest = result },
          }),
        ),
      )
    })
    expect(latest.loading).toBe(false)
    expect(latest.scripts.map(s => s.id)).toEqual(['s2'])

    await act(async () => {
      resolveSlow(makeScript('s1', '1', true))
    })

    // Version change on 's1' bypasses resolved v1 and fetches v2 cleanly.
    apiMock.getScript.mockResolvedValueOnce(makeScript('s1', '2', true))
    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, {
            refs: [{ id: 's1', version: '2' }],
            projectId: 'proj-1',
            refresh: 2,
            onResult: (result) => { latest = result },
          }),
        ),
      )
    })
    expect(latest.loading).toBe(false)
    expect(latest.scripts.map(s => s.id)).toEqual(['s1'])
    expect(latest.scripts[0].version).toBe('2')

    // Late v1 settlement must not overwrite a newer v2 resolved cache entry.
    let resolveV1!: (value: StoredScript) => void
    let resolveV2!: (value: StoredScript) => void
    apiMock.getScript
      .mockImplementationOnce(() => new Promise<StoredScript>((resolve) => { resolveV1 = resolve }))
      .mockImplementationOnce(() => new Promise<StoredScript>((resolve) => { resolveV2 = resolve }))

    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [{ id: 'race', version: '1' }], projectId: 'proj-1', refresh: 2, onResult: (result) => { latest = result } }),
        ),
      )
    })
    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [{ id: 'race', version: '2' }], projectId: 'proj-1', refresh: 2, onResult: (result) => { latest = result } }),
        ),
      )
    })
    await act(async () => {
      resolveV2(makeScript('race', '2', true))
    })
    expect(latest.scripts[0].version).toBe('2')

    await act(async () => {
      resolveV1(makeScript('race', '1', true))
    })
    await act(async () => {
      root.render(
        createElement(
          ScenarioScriptDetailsProvider,
          null,
          createElement(Probe, { refs: [{ id: 'race' }], projectId: 'proj-1', refresh: 2, onResult: (result) => { latest = result } }),
        ),
      )
    })
    expect(latest.loading).toBe(false)
    expect(latest.scripts[0].version).toBe('2')
  })
})
