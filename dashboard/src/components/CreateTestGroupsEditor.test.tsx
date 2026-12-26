// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import CreateTestGroupsEditor from './CreateTestGroupsEditor'
import { allRuntimePanelLabels, runtimePanelButton } from './runtimeTabs/groupEditorTestNavigation'
import { clampVUsersForRole, validateAggregateVUserDemand } from './observerGroupModel'
import { type LoadStageDraft, type ScenarioDraftGroup, type StoredScript } from '../types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const scripts = [
  { id: 'script-http', name: 'Checkout API', protocol: 'http', version: '1.0.0', created_at: '2026-06-01T00:00:00Z' },
  { id: 'script-browser', name: 'Login Journey', protocol: 'browser', version: '1.0.0', created_at: '2026-06-01T00:00:00Z' },
  { id: 'script-appium', name: 'iPad Search', protocol: 'appium', version: '1.0.0', created_at: '2026-06-01T00:00:00Z' },
] as StoredScript[]

function draftGroup(patch: Partial<ScenarioDraftGroup> = {}): ScenarioDraftGroup {
  return {
    name: '',
    scriptId: 'script-http',
    vusers: 10,
    rampUp: '',
    rampDown: '',
    initialization: 'at_runtime',
    ...patch,
  }
}

describe('CreateTestGroupsEditor', () => {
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
    container.remove()
    vi.clearAllMocks()
  })

  function roleSelect(): HTMLSelectElement {
    const select = Array.from(container.querySelectorAll('select')).find(element =>
      Array.from(element.options).some(option => option.value === 'observer'))
    expect(select).toBeDefined()
    return select as HTMLSelectElement
  }

  it('shows the count of a group with a device list, which its list sets', async () => {
    const onUpdateGroup = vi.fn()
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup({ scriptId: 'script-appium', role: 'observer', vusers: 3, deviceCount: 3 })]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })
    const count = Array.from(container.querySelectorAll('input')).find(input => input.value === '3 devices, 3 VUsers')
    expect(count?.readOnly).toBe(true)
    expect(Array.from(container.querySelectorAll('label')).some(label => label.textContent?.startsWith('VUsers') && label.querySelector('input[type="number"]'))).toBe(false)
    expect(Array.from(container.querySelectorAll('option')).find(option => option.value === 'at_once')?.disabled).toBe(true)
    expect(container.textContent).not.toContain('Observer canaries are capped')
  })

  it('does not offer a shared initialization to a group of one device', async () => {
    await act(async () => root.render(
      <CreateTestGroupsEditor scenarioMode="vuser_driven" groups={[draftGroup({ scriptId: 'script-appium', role: 'observer', vusers: 1, singleDevice: true })]} scripts={scripts} onAddGroup={vi.fn()} onUpdateGroup={vi.fn()} onRemoveGroup={vi.fn()} />,
    ))
    const atOnce = Array.from(container.querySelectorAll('option')).find(option => option.value === 'at_once')
    expect(atOnce?.disabled).toBe(true)
    expect(atOnce?.textContent).toBe('At once (not with one device)')
  })

  it('leaves the count editable, with a note, when only the run knows whether its script lists devices', async () => {
    await act(async () => root.render(
      <CreateTestGroupsEditor scenarioMode="vuser_driven" groups={[draftGroup({ scriptId: 'script-appium', role: 'observer', vusers: 2, deviceCountUnknown: true })]} scripts={scripts} onAddGroup={vi.fn()} onUpdateGroup={vi.fn()} onRemoveGroup={vi.fn()} />,
    ))
    expect(container.querySelector<HTMLInputElement>('input[type="number"][max="20"]')?.value).toBe('2')
    expect(container.textContent).toContain('If it does, VUsers must equal their number.')
  })

  it('gates the observer role to browser and Appium scripts', async () => {
    const onUpdateGroup = vi.fn()
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup()]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })

    const select = roleSelect()
    expect(select.value).toBe('load')
    const observerOption = Array.from(select.options).find(option => option.value === 'observer')
    expect(observerOption?.disabled).toBe(true)
    expect(observerOption?.textContent).toContain('browser and Appium scripts only')
  })

  it('offers the observer role to an Appium group, and makes a load group choosing an Appium script a one-device observer', async () => {
    const onUpdateGroup = vi.fn()
    const render = async (group: ScenarioDraftGroup) => {
      await act(async () => {
        root.render(
          <CreateTestGroupsEditor
            scenarioMode="vuser_driven"
            groups={[group]}
            scripts={scripts}
            onAddGroup={vi.fn()}
            onUpdateGroup={onUpdateGroup}
            onRemoveGroup={vi.fn()}
          />,
        )
      })
    }
    await render(draftGroup({ scriptId: 'script-appium', role: 'observer', vusers: 1 }))
    expect(Array.from(roleSelect().options).find(option => option.value === 'observer')?.disabled).toBe(false)

    await render(draftGroup())
    const scriptSelect = Array.from(container.querySelectorAll('select')).find(element =>
      Array.from(element.options).some(option => option.value === 'script-appium')) as HTMLSelectElement
    await act(async () => {
      scriptSelect.value = 'script-appium'
      scriptSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(onUpdateGroup).toHaveBeenLastCalledWith(0, { scriptId: 'script-appium', role: 'observer', vusers: 1 })
  })

  it('keeps the role of an Appium group between Appium scripts, and gives a default one-device observer the load size when it takes a load script', async () => {
    const appiumScripts = [...scripts, { id: 'script-appium-2', name: 'iPad Checkout', protocol: 'appium', version: '1.0.0', created_at: '2026-06-01T00:00:00Z' }] as StoredScript[]
    const onUpdateGroup = vi.fn()
    const render = async (group: ScenarioDraftGroup) => {
      await act(async () => {
        root.render(
          <CreateTestGroupsEditor scenarioMode="vuser_driven" groups={[group]} scripts={appiumScripts} onAddGroup={vi.fn()} onUpdateGroup={onUpdateGroup} onRemoveGroup={vi.fn()} />,
        )
      })
    }
    const pick = async (scriptId: string) => {
      const scriptSelect = Array.from(container.querySelectorAll('select')).find(element =>
        Array.from(element.options).some(option => option.value === 'script-appium-2')) as HTMLSelectElement
      await act(async () => {
        scriptSelect.value = scriptId
        scriptSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
    }
    await render(draftGroup({ scriptId: 'script-appium', role: 'load', vusers: 3 }))
    await pick('script-appium-2')
    expect(onUpdateGroup).toHaveBeenLastCalledWith(0, { scriptId: 'script-appium-2' })

    // The default group for an Appium script is made an observer when it is created, with nothing recorded.
    await render(draftGroup({ scriptId: 'script-appium', role: 'observer', vusers: 1 }))
    await pick('script-http')
    expect(onUpdateGroup).toHaveBeenLastCalledWith(0, { scriptId: 'script-http', role: 'load', vusers: 10 })
  })

  it('lets browser-script groups become observer canaries', async () => {
    const onUpdateGroup = vi.fn()
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup({ scriptId: 'script-browser' })]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })

    const select = roleSelect()
    const observerOption = Array.from(select.options).find(option => option.value === 'observer')
    expect(observerOption?.disabled).toBe(false)

    await act(async () => {
      select.value = 'observer'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(onUpdateGroup).toHaveBeenCalledWith(0, { role: 'observer', vusers: 5 })
  })

  it('shows the persisted observer role', async () => {
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup({ scriptId: 'script-browser', role: 'observer' })]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={vi.fn()}
          onRemoveGroup={vi.fn()}
        />,
      )
    })
    expect(roleSelect().value).toBe('observer')
  })

  it('clears observer role when its browser script is replaced by a non-browser script', async () => {
    const onUpdateGroup = vi.fn()
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup({ scriptId: 'script-browser', role: 'observer' })]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })

    const scriptSelect = Array.from(container.querySelectorAll('select')).find(select => (
      Array.from(select.options).some(option => option.value === 'script-http')
    ))
    expect(scriptSelect).toBeTruthy()
    if (!scriptSelect) return
    await act(async () => {
      setSelectValue(scriptSelect, 'script-http')
    })

    expect(onUpdateGroup).toHaveBeenCalledWith(0, { scriptId: 'script-http', role: 'load' })
  })

  it('enforces the observer boundary while preserving the load-group maximum', async () => {
    const onUpdateGroup = vi.fn()
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup({ scriptId: 'script-browser', role: 'observer', vusers: 5 })]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })

    const observerVusers = container.querySelector<HTMLInputElement>('input[type="number"]')
    expect(observerVusers?.max).toBe('5')
    expect(container.textContent).toContain('Observer canaries are capped at 5 VUsers.')
    expect(observerVusers).toBeTruthy()
    if (!observerVusers) return
    await act(async () => {
      setInputValue(observerVusers, '6')
    })
    expect(onUpdateGroup).toHaveBeenCalledWith(0, { vusers: 5 })

    onUpdateGroup.mockClear()
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup({ scriptId: 'script-browser', role: 'load', vusers: 1000000 })]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })
    expect(container.querySelector<HTMLInputElement>('input[type="number"]')?.max).toBe('1000000')

    await act(async () => {
      setSelectValue(roleSelect(), 'observer')
    })
    expect(onUpdateGroup).toHaveBeenCalledWith(0, { role: 'observer', vusers: 5 })
  })

  // Guards the seam, not one value: the observer role switch has two consumers
  // (this editor and TestHub) and both must land on exactly what the shared
  // clampVUsersForRole invariant says -- for the group VUsers *and* for every
  // load-stage target, since the observer envelope is validated against the
  // group's peak demand (effectiveGroupVUsers). Expectations are derived from
  // the shared helper, so re-deriving the rule locally in either consumer, or
  // clamping only one half of the demand, fails this test.
  it('switches to the observer role through the shared VUser clamp invariant', async () => {
    for (const vusers of [0, 7.5, 10, 25, 1_000_000]) {
      for (const stages of [undefined, stageSchedule(vusers)]) {
        const onUpdateGroup = vi.fn()
        await act(async () => {
          root.render(
            <CreateTestGroupsEditor
              scenarioMode="vuser_driven"
              groups={[draftGroup({ scriptId: 'script-browser', role: 'load', vusers, ...(stages ? { stages } : {}) })]}
              scripts={scripts}
              onAddGroup={vi.fn()}
              onUpdateGroup={onUpdateGroup}
              onRemoveGroup={vi.fn()}
            />,
          )
        })

        await act(async () => {
          setSelectValue(roleSelect(), 'observer')
        })

        expect(onUpdateGroup).toHaveBeenCalledTimes(1)
        const patch = onUpdateGroup.mock.calls[0][1] as Partial<ScenarioDraftGroup>
        expect(patch.role).toBe('observer')
        // Whether the editor emits a vusers patch or leaves the value alone, the
        // group it hands back must satisfy the shared observer envelope.
        expect(patch.vusers ?? vusers).toBe(clampVUsersForRole(vusers, 'observer', 'browser', 1))
        // A staged group's peak demand is its stage targets, so those must be
        // clamped by the same helper or the draft becomes unsaveable here.
        expect((patch.stages ?? stages)?.map(stage => stage.target_vusers)).toEqual(
          stages?.map(stage => (
            stage.target_vusers === undefined
              ? undefined
              : clampVUsersForRole(stage.target_vusers, 'observer', 'browser')
          )),
        )
      }
    }
  })

  // A staged group's VUsers value must stay aligned with its stage peak
  // (validateAggregateVUserDemand). Because this surface renders no inline stage
  // editor, editing VUsers scales the stage schedule proportionally and pins
  // the peak stage(s) so rounding drift never breaks validation.
  it('keeps the VUsers field editable and scales stage targets proportionally', async () => {
    const onUpdateGroup = vi.fn()
    const stages = rampedStageSchedule()
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup({ scriptId: 'script-browser', vusers: 100, stages })]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })

    const vusersInput = container.querySelector<HTMLInputElement>('input[type="number"]')
    expect(vusersInput?.value).toBe('100')
    expect(vusersInput?.disabled).toBe(false)
    expect(container.textContent).toContain('Stage targets scale proportionally from this peak of 100 VUsers')
    expect(vusersInput).toBeTruthy()
    if (!vusersInput) return
    await act(async () => {
      setInputValue(vusersInput, '200')
    })

    const patch = onUpdateGroup.mock.calls[0]?.[1] as Partial<ScenarioDraftGroup>
    expect(patch.vusers).toBe(200)
    expect(patch.stages?.map(stage => stage.target_vusers)).toEqual([100, 200, undefined])
    expect(validateAggregateVUserDemand([{ vusers: 200, stages: patch.stages }])).toBeUndefined()
  })

  it('preserves baseline stage proportions across backspacing and multi-digit typing in Peak VUsers', async () => {
    const initialStages: LoadStageDraft[] = [
      { type: 'ramp_up', duration: '1m', target_vusers: 10 },
      { type: 'hold', duration: '3m', target_vusers: 50 },
      { type: 'hold', duration: '2m', target_vusers: 100 },
    ]
    let currentGroups = [draftGroup({ scriptId: 'script-browser', vusers: 100, stages: initialStages })]
    const renderGroups = () => root.render(
      <CreateTestGroupsEditor
        scenarioMode="vuser_driven"
        groups={currentGroups}
        scripts={scripts}
        onAddGroup={vi.fn()}
        onUpdateGroup={(index, patch) => {
          currentGroups = currentGroups.map((group, idx) => (idx === index ? { ...group, ...patch } : group))
          renderGroups()
        }}
        onRemoveGroup={vi.fn()}
      />,
    )
    await act(async () => renderGroups())

    const vusersInput = () => container.querySelector<HTMLInputElement>('input[type="number"]')!
    // Backspacing all digits leaves the draft empty & aria-invalid without flattening stages to [1, 1, 1]
    await act(async () => setInputValue(vusersInput(), ''))
    expect(vusersInput().value).toBe('')
    expect(vusersInput().getAttribute('aria-invalid')).toBe('true')
    expect(currentGroups[0].stages?.map(stage => stage.target_vusers)).toEqual([10, 50, 100])

    // Typing '1' -> '5' -> '0' (150) scales from the preserved baseline [10, 50, 100] -> [15, 75, 150]
    await act(async () => setInputValue(vusersInput(), '1'))
    expect(currentGroups[0].stages?.map(stage => stage.target_vusers)).toEqual([1, 1, 1])
    await act(async () => setInputValue(vusersInput(), '15'))
    await act(async () => setInputValue(vusersInput(), '150'))
    expect(currentGroups[0].vusers).toBe(150)
    expect(currentGroups[0].stages?.map(stage => stage.target_vusers)).toEqual([15, 75, 150])

    // Blurring clears transient baseline, and blanking then blurring reverts cleanly to committed vusers
    await act(async () => {
      vusersInput().dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    await act(async () => setInputValue(vusersInput(), ''))
    expect(vusersInput().value).toBe('')
    await act(async () => {
      vusersInput().dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    expect(vusersInput().value).toBe('150')
    expect(currentGroups[0].stages?.map(stage => stage.target_vusers)).toEqual([15, 75, 150])
  })

  it('scales down to minimum 1 VUser without leaving 0-VUser cooldown stages non-zero', async () => {
    const onUpdateGroup = vi.fn()
    const stages: ScenarioDraftGroup['stages'] = [
      { name: 'Warmup', type: 'ramp', duration: '1m', target_vusers: 3 },
      { name: 'Peak', type: 'steady', duration: '2m', target_vusers: 10 },
      { name: 'Cooldown', type: 'ramp_down', duration: '1m', target_vusers: 0 },
    ]
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup({ scriptId: 'script-browser', vusers: 10, stages })]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })

    const vusersInput = container.querySelector<HTMLInputElement>('input[type="number"]')!
    await act(async () => {
      setInputValue(vusersInput, '1')
    })
    const patch = onUpdateGroup.mock.calls[0]?.[1] as Partial<ScenarioDraftGroup>
    expect(patch.vusers).toBe(1)
    expect(patch.stages?.map(stage => stage.target_vusers)).toEqual([1, 1, 0])
    expect(validateAggregateVUserDemand([{ vusers: 1, stages: patch.stages }])).toBeUndefined()
  })

  // The lock must not become its own trap: a group whose VUsers already
  // disagrees with its stage peak is rejected by the shared validator, so the
  // field stays editable until the invariant it enforces actually holds.
  it('keeps the VUsers field editable while a staged group disagrees with its peak', async () => {
    const onUpdateGroup = vi.fn()
    const stages = rampedStageSchedule()
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup({ scriptId: 'script-browser', vusers: 40, stages })]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })
    expect(validateAggregateVUserDemand([{ vusers: 40, stages }])).toContain('peak stage target of 100')

    const vusersInput = container.querySelector<HTMLInputElement>('input[type="number"]')
    expect(vusersInput?.disabled).toBe(false)
    expect(container.textContent).toContain('must match its peak stage target of 100 VUsers')
    expect(vusersInput).toBeTruthy()
    if (!vusersInput) return
    await act(async () => {
      setInputValue(vusersInput, '100')
    })
    expect(onUpdateGroup).toHaveBeenCalledWith(0, { vusers: 100 })
  })

  // The observer clamp rewrites the whole stage schedule, not just its peak,
  // and this surface renders no stage editor -- so the switch back to load must
  // undo the editor's own clamp. Otherwise a mis-click permanently flattens a
  // 50 -> 100 ramp into a flat 10 and still validates, which is worse than the
  // loud rejection the clamp was introduced to remove.
  it('restores the pre-observer stage schedule and VUsers when the role returns to load', async () => {
    const onUpdateGroup = vi.fn()
    const stages = rampedStageSchedule()
    const group = draftGroup({ scriptId: 'script-browser', role: 'load', vusers: 100, stages })
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[group]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })

    await act(async () => {
      setSelectValue(roleSelect(), 'observer')
    })
    const clamped = { ...group, ...(onUpdateGroup.mock.calls[0][1] as Partial<ScenarioDraftGroup>) }
    expect(clamped.vusers).toBe(5)
    expect(clamped.stages?.map(stage => stage.target_vusers)).toEqual([5, 5, undefined])

    onUpdateGroup.mockClear()
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[clamped]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })
    await act(async () => {
      setSelectValue(roleSelect(), 'load')
    })

    const restored = { ...clamped, ...(onUpdateGroup.mock.calls[0][1] as Partial<ScenarioDraftGroup>) }
    expect(restored.role).toBe('load')
    expect(restored.vusers).toBe(100)
    expect(restored.stages?.map(stage => stage.target_vusers)).toEqual([50, 100, undefined])
    expect(validateAggregateVUserDemand([restored])).toBeUndefined()
  })

  // Restoring must undo the editor's clamp, never a deliberate edit made while
  // the group was an observer.
  it('leaves a deliberately edited observer group alone when the role returns to load', async () => {
    const onUpdateGroup = vi.fn()
    const group = draftGroup({ scriptId: 'script-browser', role: 'load', vusers: 100, stages: rampedStageSchedule() })
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[group]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })
    await act(async () => {
      setSelectValue(roleSelect(), 'observer')
    })

    const edited = {
      ...group,
      ...(onUpdateGroup.mock.calls[0][1] as Partial<ScenarioDraftGroup>),
      vusers: 4,
      stages: stageSchedule(4),
    }
    onUpdateGroup.mockClear()
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[edited]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={onUpdateGroup}
          onRemoveGroup={vi.fn()}
        />,
      )
    })
    await act(async () => {
      setSelectValue(roleSelect(), 'load')
    })

    expect(onUpdateGroup).toHaveBeenCalledWith(0, { role: 'load' })
  })
  describe('per-group runtime settings', () => {
    function mockApi(scriptConfig: Record<string, unknown>, scriptBlocks: Record<string, unknown[]> = { actions: [] }) {
      const calls: string[] = []
      vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
        const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
        calls.push(url)
        const body = url.includes('/scripts/script-http')
          ? { id: 'script-http', name: 'Checkout API', protocol: 'http', version: '1.0.0', created_at: '', script: { name: 'Checkout API', protocol: 'http', config: scriptConfig, ...scriptBlocks } }
          : { config: {} }
        return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
      })
      return calls
    }
    async function flushAll() {
      for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve() })
    }
    function dialog() {
      return document.querySelector('[data-testid="create-test-group-runtime-dialog"]') as HTMLElement | null
    }
    async function click(scope: ParentNode, label: string) {
      const button = Array.from(scope.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent === label || candidate.getAttribute('aria-label') === label)
      if (!button) throw new Error(`button ${label} not found`)
      await act(async () => button.click())
      await flushAll()
    }
    function summarySource(label: string) {
      const row = Array.from(dialog()!.querySelectorAll('.runtime-override-row')).find(candidate => candidate.querySelector('td')?.textContent === label)
      return row?.querySelector('.runtime-source-badge')?.textContent
    }
    afterEach(() => vi.restoreAllMocks())

    it('opens the group editor over the real script config and saves a partial row for that group only', async () => {
      const calls = mockApi({ log: { level: 'debug' }, http: { request_timeout_ms: 7000 } })
      const onUpdateGroup = vi.fn()
      const groupRow = { log: { level: 'extended' }, http: { request_timeout_ms: 5000 }, log_level: '', auto_transactions: '', override_fields: ['log.level', 'http.request_timeout_ms'] }
      await act(async () => {
        root.render(
          <CreateTestGroupsEditor
            scenarioMode="vuser_driven"
            groups={[draftGroup({ name: 'Buyers', runtimeSettings: groupRow }), draftGroup({ name: 'Browsers', scriptId: 'script-browser' })]}
            scripts={scripts}
            testRuntimeSettings={{ log_level: '', auto_transactions: '', think_time: { type: 'fixed', mean_ms: 250 }, override_fields: ['think_time'] }}
            onAddGroup={vi.fn()}
            onUpdateGroup={onUpdateGroup}
            onRemoveGroup={vi.fn()}
          />,
        )
      })
      expect(container.querySelector('[data-testid="create-test-group-0-runtime-overrides"]')?.textContent).toBe('Group overrides set')
      expect(container.querySelector('[data-testid="create-test-group-1-runtime-overrides"]')).toBeNull()
      await click(container, 'Runtime settings for Buyers')
      expect(dialog()?.textContent).toContain('Runtime settings · Buyers')
      // The listed script is a summary, so its full definition is read for the inherited layer.
      expect(calls.some(url => url.includes('/scripts/script-http'))).toBe(true)
      expect(summarySource('VUser log level')).toBe('Group override')
      // The test-wide row is the layer below the group: its values read as the test's.
      expect(summarySource('Think time')).toBe('Test override')
      await click(dialog()!, 'Reset to inherited (VUser log level)')
      expect(summarySource('VUser log level')).toBe('Script value')
      expect(onUpdateGroup).not.toHaveBeenCalled()
      await click(dialog()!, 'Apply to group')
      expect(dialog()).toBeNull()
      expect(onUpdateGroup).toHaveBeenCalledTimes(1)
      const [index, patch] = onUpdateGroup.mock.calls[0]
      expect(index).toBe(0)
      expect(patch.runtimeSettings.override_fields).toEqual(['http.request_timeout_ms'])
      expect(patch.runtimeSettings.http).toEqual({ request_timeout_ms: 5000 })
    })

    it('offers the WebSocket tab when the fetched HTTP script runs ws_* steps', async () => {
      const tabs = () => allRuntimePanelLabels(dialog()!)
      const renderEditor = async () => {
        await act(async () => {
          root.render(
            <CreateTestGroupsEditor
              scenarioMode="vuser_driven"
              groups={[draftGroup({ name: 'Buyers' })]}
              scripts={scripts}
              onAddGroup={vi.fn()}
              onUpdateGroup={vi.fn()}
              onRemoveGroup={vi.fn()}
            />,
          )
        })
        await click(container, 'Runtime settings for Buyers')
      }
      mockApi({}, { actions: [{ name: 'open', type: 'ws_connect', target: '/socket' }] })
      await renderEditor()
      expect(tabs()).toContain('WebSocket')
      await click(dialog()!, 'Cancel')
      vi.restoreAllMocks()
      mockApi({}, { actions: [{ name: 'home', type: 'request', method: 'GET', target: '/' }] })
      await act(async () => { root.unmount() })
      root = createRoot(container)
      await renderEditor()
      expect(tabs()).not.toContain('WebSocket')
    })

    it('discards edits on Cancel and leaves an unedited group alone on Apply', async () => {
      mockApi({})
      const onUpdateGroup = vi.fn()
      await act(async () => {
        root.render(
          <CreateTestGroupsEditor
            scenarioMode="vuser_driven"
            groups={[draftGroup({ name: 'Buyers', runtimeSettings: { log_level: '', auto_transactions: '', pacing: { type: 'fixed_delay', delay_ms: 5 } } })]}
            scripts={scripts}
            onAddGroup={vi.fn()}
            onUpdateGroup={onUpdateGroup}
            onRemoveGroup={vi.fn()}
          />,
        )
      })
      const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
      await click(container, 'Runtime settings for Buyers')
      await click(dialog()!, 'Reset to inherited (Pacing)')
      await click(dialog()!, 'Cancel')
      expect(confirm).toHaveBeenCalledTimes(1)
      await click(container, 'Runtime settings for Buyers')
      expect(summarySource('Pacing')).toBe('Group override')
      await click(dialog()!, 'Apply to group')
      expect(onUpdateGroup).not.toHaveBeenCalled()
    })

    it('asks before Escape, the backdrop or Close drop an edit, and closes an untouched editor at once', async () => {
      mockApi({})
      const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
      await act(async () => {
        root.render(
          <CreateTestGroupsEditor
            scenarioMode="vuser_driven"
            groups={[draftGroup({ name: 'Buyers', runtimeSettings: { log_level: '', auto_transactions: '', pacing: { type: 'fixed_delay', delay_ms: 5 } } })]}
            scripts={scripts}
            onAddGroup={vi.fn()}
            onUpdateGroup={vi.fn()}
            onRemoveGroup={vi.fn()}
          />,
        )
      })
      const pressEscape = async () => {
        await act(async () => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })) })
        await flushAll()
      }
      await click(container, 'Runtime settings for Buyers')
      expect(dialog()?.textContent).toContain('Apply keeps these overrides on the group. Nothing is saved until you submit the test.')
      await pressEscape()
      expect(confirm).not.toHaveBeenCalled()
      expect(dialog()).toBeNull()

      await click(container, 'Runtime settings for Buyers')
      await click(dialog()!, 'Reset to inherited (Pacing)')
      await pressEscape()
      await act(async () => { (document.querySelector('.create-test-group-runtime-overlay') as HTMLElement).click() })
      await flushAll()
      await click(dialog()!, 'Close')
      expect(confirm).toHaveBeenCalledTimes(3)
      expect(dialog()).not.toBeNull()
      expect(summarySource('Pacing')).not.toBe('Group override')
      confirm.mockReturnValue(true)
      await pressEscape()
      expect(dialog()).toBeNull()
    })

    it('keeps the compact iteration showing the row value when Apply changes another field', async () => {
      mockApi({})
      const onUpdateGroup = vi.fn()
      await act(async () => {
        root.render(
          <CreateTestGroupsEditor
            scenarioMode="vuser_driven"
            groups={[draftGroup({ name: 'Buyers', iterations: 4, iterationPayloadSource: 'runtime', runtimeSettings: { log_level: '', auto_transactions: '', run_logic: { iterations: 4 }, http: { request_timeout_ms: 5000 }, override_fields: ['run_logic.iterations', 'http.request_timeout_ms'] } })]}
            scripts={scripts}
            onAddGroup={vi.fn()}
            onUpdateGroup={onUpdateGroup}
            onRemoveGroup={vi.fn()}
          />,
        )
      })
      await click(container, 'Runtime settings for Buyers')
      await click(dialog()!, 'Reset to inherited (HTTP transport)')
      await click(dialog()!, 'Apply to group')
      const patch = onUpdateGroup.mock.calls[0][1]
      // The row still runs 4 iterations, so the card shows 4 rather than the script default.
      expect(patch.iterations).toBe(4)
      expect(patch.iterationPayloadSource).toBe('runtime')
      expect(patch.runtimeSettings.override_fields).toEqual(['run_logic.iterations'])
    })

    it('drops a compact iteration shown from the runtime row when the row stops owning it', async () => {
      mockApi({})
      const onUpdateGroup = vi.fn()
      await act(async () => {
        root.render(
          <CreateTestGroupsEditor
            scenarioMode="vuser_driven"
            groups={[draftGroup({ name: 'Buyers', iterations: 4, iterationPayloadSource: 'runtime', runtimeSettings: { log_level: '', auto_transactions: '', run_logic: { iterations: 4 }, http: { request_timeout_ms: 5000 }, override_fields: ['run_logic.iterations', 'http.request_timeout_ms'] } })]}
            scripts={scripts}
            onAddGroup={vi.fn()}
            onUpdateGroup={onUpdateGroup}
            onRemoveGroup={vi.fn()}
          />,
        )
      })
      await click(container, 'Runtime settings for Buyers')
      await click(dialog()!, 'Reset to inherited (Iterations per VUser)')
      await click(dialog()!, 'Apply to group')
      const patch = onUpdateGroup.mock.calls[0][1]
      expect(patch.iterations).toBeUndefined()
      expect('iterations' in patch).toBe(true)
      expect(patch.iterationPayloadSource).toBeUndefined()
      expect(patch.runtimeSettings.override_fields).toEqual(['http.request_timeout_ms'])
    })

    it('keeps a cleared Iterations override cleared when the row lists another run logic field', async () => {
      mockApi({})
      const onUpdateGroup = vi.fn()
      await act(async () => {
        root.render(
          <CreateTestGroupsEditor
            scenarioMode="vuser_driven"
            groups={[draftGroup({ name: 'Buyers', iterations: 4, iterationPayloadSource: 'runtime', runtimeSettings: { log_level: '', auto_transactions: '', run_logic: { iterations: 4, auto_transactions: 'per_action' }, override_fields: ['run_logic.iterations', 'run_logic.auto_transactions'] } })]}
            scripts={scripts}
            onAddGroup={vi.fn()}
            onUpdateGroup={onUpdateGroup}
            onRemoveGroup={vi.fn()}
          />,
        )
      })
      await click(container, 'Runtime settings for Buyers')
      await click(dialog()!, 'Reset to inherited (Iterations per VUser)')
      await click(dialog()!, 'Apply to group')
      const patch = onUpdateGroup.mock.calls[0][1]
      expect(patch.runtimeSettings.override_fields).toEqual(['run_logic.auto_transactions'])
      expect(patch.iterations).toBeUndefined()
      expect(patch.iterationPayloadSource).toBeUndefined()
    })

    async function openPacingTab() {
      await click(container, 'Runtime settings for Buyers')
      const tab = runtimePanelButton(dialog()!, 'Iteration pacing')
      await act(async () => tab.click())
    }

    it('hides the LLM quota override for a group whose script runs no LLM actions', async () => {
      mockApi({}, { actions: [{ name: 'get', type: 'http' }] })
      await act(async () => {
        root.render(
          <CreateTestGroupsEditor
            scenarioMode="vuser_driven"
            groups={[draftGroup({ name: 'Buyers' })]}
            scripts={scripts}
            onAddGroup={vi.fn()}
            onUpdateGroup={vi.fn()}
            onRemoveGroup={vi.fn()}
          />,
        )
      })
      await openPacingTab()
      expect(dialog()!.querySelector('[data-testid="pacing-quota-editor"]')).toBeNull()
    })

    it('offers the LLM quota override for a group whose script runs LLM actions', async () => {
      mockApi({}, { init: [{ name: 'chat', type: 'llm_request' }], actions: [] })
      await act(async () => {
        root.render(
          <CreateTestGroupsEditor
            scenarioMode="vuser_driven"
            groups={[draftGroup({ name: 'Buyers' })]}
            scripts={scripts}
            onAddGroup={vi.fn()}
            onUpdateGroup={vi.fn()}
            onRemoveGroup={vi.fn()}
          />,
        )
      })
      await openPacingTab()
      expect(dialog()!.querySelector('[data-testid="pacing-quota-editor"]')).not.toBeNull()
    })
  })

  it('labels group remove icon buttons by group name for assistive technology', async () => {
    await act(async () => {
      root.render(
        <CreateTestGroupsEditor
          scenarioMode="vuser_driven"
          groups={[draftGroup({ name: 'Buyers' }), draftGroup({ name: '' })]}
          scripts={scripts}
          onAddGroup={vi.fn()}
          onUpdateGroup={vi.fn()}
          onRemoveGroup={vi.fn()}
        />,
      )
    })
    const removeButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.btn-remove'))
    expect(removeButtons.map(button => button.getAttribute('aria-label'))).toEqual([
      'Remove Buyers',
      'Remove group 2',
    ])
  })
})

function rampedStageSchedule(): LoadStageDraft[] {
  return [
    { type: 'ramp_up', duration: '1m', target_vusers: 50 },
    { type: 'hold', duration: '5m', target_vusers: 100 },
    { type: 'ramp_down', duration: '1m' },
  ]
}

function stageSchedule(peak: number): LoadStageDraft[] {
  return [
    { type: 'ramp_up', duration: '1m', target_vusers: peak },
    { type: 'hold', duration: '5m', target_vusers: peak },
    { type: 'ramp_down', duration: '1m' },
  ]
}

function setSelectValue(select: HTMLSelectElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
  setter?.call(select, value)
  select.dispatchEvent(new Event('change', { bubbles: true }))
}

function setInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('change', { bubbles: true }))
}
