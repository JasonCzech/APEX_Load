// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { TestSummary } from '../types'
import { CommandGroupActionsMenu } from './CommandGroupActionsMenu'
import RuntimeAdjustmentDialog from './RuntimeAdjustmentDialog'
import { proportionalVUserTargets, runtimeAdjustmentTargets } from './runtimeAdjustmentModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const testRun: TestSummary = {
  id: 'run-1', name: 'Checkout', status: 'RUNNING', total_vusers: 12, duration: '10m', created_at: '',
  groups: [
    { name: 'Buyers', script_id: 's1', script_name: 'Buyers', protocol: 'http', vusers: 10 },
    { name: 'Observer', script_id: 's2', script_name: 'Observer', protocol: 'http', role: 'observer', vusers: 2 },
  ],
}

describe('RuntimeAdjustmentDialog', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    vi.restoreAllMocks()
    document.querySelector('.runtime-adjustment-backdrop')?.remove()
    container.remove()
  })

  async function click(label: string) {
    const button = Array.from(document.querySelectorAll('button')).find(candidate => candidate.textContent?.includes(label))
    if (!button) throw new Error(`button not found: ${label}`)
    await act(async () => { button.click(); await Promise.resolve(); await Promise.resolve() })
  }

  it('previews selected group changes before enabling apply', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      test_id: 'run-1', decision: 'allowed', revision: 'rev-1', conflicts: [],
      impact: { scenario_duration: '15m0s', scenario_end_at: '2026-08-18T15:00:00Z', peak_vusers: 12, recommended_generators: 1 },
      groups: [
        { name: 'Buyers', current_duration: '10m0s', target_duration: '15m0s', current_vusers: 10, target_vusers: 10, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
        { name: 'Observer', current_duration: '10m0s', target_duration: '15m0s', current_vusers: 2, target_vusers: 2, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
      ],
    }), { status: 200, headers: { 'Content-Type': 'application/json' } }))

    await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} onClose={() => {}} onApplied={() => {}} />))
    await click('Stage duration')
    expect((document.querySelector('[aria-label="Buyers target duration"]') as HTMLInputElement).value).toBe('15m')
    expect((document.querySelector('[aria-label="Observer target duration"]') as HTMLInputElement).value).toBe('15m')

    const applyButton = Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Apply changes') as HTMLButtonElement
    expect(applyButton.disabled).toBe(true)
    await click('Review changes')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).toContain('Ready to apply')
    expect(applyButton.disabled).toBe(false)
  })

  it('does not bulk-scale observer groups', async () => {
    await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} onClose={() => {}} onApplied={() => {}} />))
    await click('Stage load')
    expect((document.querySelector('[aria-label="Buyers target VUsers"]') as HTMLInputElement).value).toBe('11')
    expect((document.querySelector('[aria-label="Observer target VUsers"]') as HTMLInputElement).value).toBe('2')
  })

  it('changes only the duration of a group with a device list', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({ test_id: 'run-1', decision: 'allowed', revision: 'rev-1', conflicts: [], groups: [], impact: { scenario_duration: '10m0s', peak_vusers: 14, recommended_generators: 1 } }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    const phones = { name: 'Phones', script_id: 's3', script_name: 'Phones', protocol: 'appium', role: 'load' as const, vusers: 8, device_count: 8 }
    await act(async () => root.render(<RuntimeAdjustmentDialog test={{ ...testRun, groups: [testRun.groups![0], phones] }} onClose={() => {}} onApplied={() => {}} />))
    expect((document.querySelector('[aria-label="Phones target VUsers"]') as HTMLInputElement).disabled).toBe(true)
    expect(document.body.textContent).toContain('Runs one VUser per listed device')
    await click('Stage load')
    expect((document.querySelector('[aria-label="Buyers target VUsers"]') as HTMLInputElement).value).toBe('11')
    expect((document.querySelector('[aria-label="Phones target VUsers"]') as HTMLInputElement).value).toBe('8')
    await click('Review changes')
    const body = JSON.parse(String((fetchMock.mock.calls[0][1] as RequestInit).body)) as { groups: unknown[] }
    expect(body.groups).toEqual([
      { name: 'Buyers', target_duration: '10m', target_vusers: 11 },
      { name: 'Phones', target_duration: '10m' },
    ])
    expect(document.body.textContent).toContain('Shorten its duration to end it early.')
    await act(async () => root.render(<RuntimeAdjustmentDialog key="pinned" test={{ ...testRun, stop_at: '2026-12-22T00:00:00Z', groups: [testRun.groups![0], phones] }} onClose={() => {}} onApplied={() => {}} />))
    expect(document.body.textContent).toContain('Runs one VUser per listed device')
    expect(document.body.textContent).not.toContain('Shorten its duration')
  })

  it('rounds scenario-wide load changes deterministically', () => {
    const targets = proportionalVUserTargets([
      { name: 'Bravo', selected: true, vusers: 3 },
      { name: 'Alpha', selected: true, vusers: 3 },
    ], 1.5)
    expect(targets.get('Alpha')).toBe(5)
    expect(targets.get('Bravo')).toBe(4)
  })

  it('does not allow preview with fractional or out-of-range VUser targets', async () => {
    await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} onClose={() => {}} onApplied={() => {}} />))
    const target = document.querySelector('[aria-label="Buyers target VUsers"]') as HTMLInputElement
    const review = Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Review changes') as HTMLButtonElement
    const setNativeValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set

    await act(async () => {
      setNativeValue?.call(target, '1.5')
      target.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(review.disabled).toBe(true)

    expect(document.body.textContent).toContain('Fix the highlighted group values before reviewing.')

    await act(async () => {
      setNativeValue?.call(target, '10')
      target.dispatchEvent(new Event('input', { bubbles: true }))
    })
    // 10 is the running target: nothing would change, and the dialog says so.
    expect(review.disabled).toBe(true)
    expect(document.body.textContent).toContain('Nothing to change yet')

    await act(async () => {
      setNativeValue?.call(target, '12')
      target.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(review.disabled).toBe(false)
  })

  it('explains an invalid staged change next to its field', async () => {
    await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} onClose={() => {}} onApplied={() => {}} />))
    const amount = document.querySelector('[aria-label="Duration change amount"]') as HTMLInputElement
    const setNativeValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      setNativeValue?.call(amount, 'soon')
      amount.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(amount.getAttribute('aria-invalid')).toBe('true')
    expect(document.getElementById(amount.getAttribute('aria-describedby') || '')?.textContent).toContain('Enter a duration')
    expect(Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Stage duration')?.disabled).toBe(true)
  })

  it('refreshes control targets from applied VUser and TPS results', () => {
    expect(runtimeAdjustmentTargets([
      { name: 'Buyers', target_vusers: 2 },
      { name: 'Goal', target_vusers: 8, target_tps: 12.5 },
    ])).toEqual({ Buyers: 2, Goal: 12.5 })
  })

  it('displays live group telemetry and CommandTargetIndicator without range sliders', async () => {
    await act(async () => root.render(
      <RuntimeAdjustmentDialog
        test={testRun}
        liveGroups={[{
          key: 'Buyers',
          name: 'Buyers',
          protocol: 'http',
          current: 8,
          target: 10,
          targetVusers: 10,
          targetMode: 'vusers',
          tps: 42.3,
          rate: 42.3,
          art: 112,
          p95: 240,
          p99: 310,
          errorPct: 1.25,
          attempts: 400,
          errors: 5,
          color: 'var(--chart-1)',
        }]}
        rateColumnLabel="Requests/s (10 s avg)"
        errorColumnLabel="Error rate (requests, run to date)"
        onClose={() => {}}
        onApplied={() => {}}
      />,
    ))

    expect(document.querySelector('input[type="range"]')).toBeNull()
    expect(document.body.textContent).toContain('42.3')
    expect(document.body.textContent).toContain('112 ms · 240 ms')
    expect(document.body.textContent).toContain('1.25%')
    const indicator = document.querySelector('[aria-label="Current 8 VUsers, target 10 VUsers"]')
    expect(indicator).not.toBeNull()
    expect(indicator?.getAttribute('data-current-load')).toBe('8')
    expect(indicator?.getAttribute('data-target-load')).toBe('10')
  })

  it('locks duration fields and omits target_duration when stop_at pins the run', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      test_id: 'run-1', decision: 'allowed', revision: 'rev-stop', conflicts: [],
      impact: { scenario_duration: '10m0s', scenario_end_at: '2026-08-18T15:10:00Z', peak_vusers: 17, recommended_generators: 1 },
      groups: [
        { name: 'Buyers', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 10, target_vusers: 15, runtime_state: 'running', effective_end_at: '2026-08-18T15:10:00Z' },
        { name: 'Observer', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 2, target_vusers: 2, runtime_state: 'running', effective_end_at: '2026-08-18T15:10:00Z' },
      ],
    }), { status: 200, headers: { 'Content-Type': 'application/json' } }))

    const stopAtTest: TestSummary = { ...testRun, stop_at: '2026-08-18T15:10:00Z' }
    await act(async () => root.render(<RuntimeAdjustmentDialog test={stopAtTest} onClose={() => {}} onApplied={() => {}} />))

    expect(document.body.textContent).toContain('Duration is pinned to the scheduled stop time')
    expect((document.querySelector('[aria-label="Buyers target duration"]') as HTMLInputElement).disabled).toBe(true)

    const buyersVUsers = document.querySelector('[aria-label="Buyers target VUsers"]') as HTMLInputElement
    const setNativeValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      setNativeValue?.call(buyersVUsers, '15')
      buyersVUsers.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await click('Review changes')

    const body = JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body))
    expect(body.groups[0]).toEqual({ name: 'Buyers', target_vusers: 15 })
    expect(body.groups[0].target_duration).toBeUndefined()
  })

  it('auto-previews after debounce and supports prototypeMode local preview & apply', async () => {
    vi.useFakeTimers()
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      test_id: 'run-1', decision: 'allowed', revision: 'rev-debounce', conflicts: [],
      impact: { scenario_duration: '10m0s', scenario_end_at: '2026-08-18T15:10:00Z', peak_vusers: 22, recommended_generators: 1 },
      groups: [
        { name: 'Buyers', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 10, target_vusers: 20, runtime_state: 'running' },
        { name: 'Observer', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 2, target_vusers: 2, runtime_state: 'running' },
      ],
    }), { status: 200, headers: { 'Content-Type': 'application/json' } }))

    try {
      await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} onClose={() => {}} onApplied={() => {}} />))
      const buyersVUsers = document.querySelector('[aria-label="Buyers target VUsers"]') as HTMLInputElement
      const setNativeValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      await act(async () => {
        setNativeValue?.call(buyersVUsers, '20')
        buyersVUsers.dispatchEvent(new Event('input', { bubbles: true }))
      })
      expect(fetchMock).not.toHaveBeenCalled()
      await act(async () => {
        await vi.advanceTimersByTimeAsync(350)
      })
      expect(fetchMock).toHaveBeenCalledTimes(1)
      expect(document.body.textContent).toContain('Ready to apply')
    } finally {
      vi.useRealTimers()
    }

    const onApplied = vi.fn()
    const onClose = vi.fn()
    await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} prototypeMode onClose={onClose} onApplied={onApplied} />))
    await click('+10%')
    expect(document.body.textContent).toContain('Ready to apply')
    await click('Apply changes')
    expect(onApplied).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('keeps cleared numeric inputs empty without previewing 0 VUsers and disables review', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('{}', { status: 200 }))
    await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} onClose={() => {}} onApplied={() => {}} />))
    const input = document.querySelector('[aria-label="Buyers target VUsers"]') as HTMLInputElement
    const setNativeValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      setNativeValue?.call(input, '')
      input.dispatchEvent(new Event('input', { bubbles: true }))
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(input.value).toBe('')
    expect(input.getAttribute('aria-invalid')).toBe('true')
    const review = Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Review changes') as HTMLButtonElement
    expect(review.disabled).toBe(true)
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 350)) })
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('aborts in-flight apply on unmount without invoking onApplied or onClose', async () => {
    const previewJson = JSON.stringify({
      test_id: 'run-1', decision: 'allowed', revision: 'rev-1', conflicts: [],
      impact: { scenario_duration: '10m0s', scenario_end_at: '2026-08-18T15:00:00Z', peak_vusers: 13, recommended_generators: 1 },
      groups: [
        { name: 'Buyers', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 10, target_vusers: 11, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
        { name: 'Observer', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 2, target_vusers: 2, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
      ],
    })

    let resolveApply: ((res: Response) => void) | null = null
    let applySignal: AbortSignal | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input)
      if (url.includes('preview')) return Promise.resolve(new Response(previewJson, { status: 200, headers: { 'Content-Type': 'application/json' } }))
      applySignal = init?.signal ?? undefined
      return new Promise<Response>(resolve => { resolveApply = resolve })
    })

    const onApplied = vi.fn()
    const onClose = vi.fn()
    await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} onClose={onClose} onApplied={onApplied} />))
    await click('+10%')
    await click('Review changes')
    await click('Apply changes')
    expect(applySignal?.aborted).toBe(false)

    await act(async () => root.unmount())
    expect(applySignal?.aborted).toBe(true)
    await act(async () => {
      resolveApply?.(new Response(previewJson, { status: 200, headers: { 'Content-Type': 'application/json' } }))
      await Promise.resolve()
    })
    expect(onApplied).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('fires only one preview request when clicking Use safe maximum', async () => {
    const blockedPreview = {
      test_id: 'run-1',
      decision: 'blocked',
      revision: 'rev-1',
      conflicts: [{ code: 'capacity', message: 'Exceeds pool capacity' }],
      impact: { scenario_duration: '10m0s', scenario_end_at: '2026-08-18T15:00:00Z', peak_vusers: 100, recommended_generators: 1 },
      groups: [
        { name: 'Buyers', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 10, target_vusers: 100, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
        { name: 'Observer', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 2, target_vusers: 2, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
      ],
      safe_proposal: {
        transition: 'gradual' as const,
        ramp_duration: '1m',
        groups: [
          { name: 'Buyers', target_duration: '10m0s', target_vusers: 20 },
          { name: 'Observer', target_duration: '10m0s', target_vusers: 2 },
        ],
      },
    }
    const allowedPreview = { ...blockedPreview, decision: 'allowed', conflicts: [] }
    const fetchMock = vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(new Response(JSON.stringify(blockedPreview), { status: 200, headers: { 'Content-Type': 'application/json' } }))
      .mockResolvedValueOnce(new Response(JSON.stringify(allowedPreview), { status: 200, headers: { 'Content-Type': 'application/json' } }))

    await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} onClose={() => {}} onApplied={() => {}} />))
    await click('+10%')
    await click('Review changes')
    expect(fetchMock).toHaveBeenCalledTimes(1)

    await click('Use safe maximum')
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 350)) })
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('CommandGroupActionsMenu keeps focus across parent re-renders and returns focus on Tab', async () => {
    const anchor = document.createElement('button')
    anchor.textContent = 'Buyers group actions'
    document.body.appendChild(anchor)

    const onClose = vi.fn()
    const request = { group: 'Buyers', scriptId: 's1', x: 20, y: 20, anchor }

    try {
      await act(async () => root.render(
        <CommandGroupActionsMenu
          request={request}
          onClose={() => onClose()}
          onOpenGroupSettings={() => {}}
        />,
      ))
      const items = Array.from(document.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]'))
      expect(items.length).toBeGreaterThanOrEqual(2)
      expect(document.activeElement).toBe(items[0])

      // Arrow down to the second item, then re-render parent with a new inline onClose closure.
      await act(async () => {
        items[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
      })
      expect(document.activeElement).toBe(items[1])

      await act(async () => root.render(
        <CommandGroupActionsMenu
          request={request}
          onClose={() => onClose()}
          onOpenGroupSettings={() => {}}
        />,
      ))
      expect(document.activeElement).toBe(items[1])

      await act(async () => {
        items[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }))
      })
      expect(onClose).toHaveBeenCalledTimes(1)
      expect(document.activeElement).toBe(anchor)
    } finally {
      anchor.remove()
    }
  })

  it('aborts in-flight preview and keeps Apply disabled when draft becomes invalid mid-flight', async () => {
    const previewJson = JSON.stringify({
      test_id: 'run-1', decision: 'allowed', revision: 'rev-1', conflicts: [],
      impact: { scenario_duration: '10m0s', scenario_end_at: '2026-08-18T15:00:00Z', peak_vusers: 13, recommended_generators: 1 },
      groups: [
        { name: 'Buyers', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 10, target_vusers: 11, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
        { name: 'Observer', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 2, target_vusers: 2, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
      ],
    })
    let resolvePreview: ((res: Response) => void) | null = null
    let previewSignal: AbortSignal | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation((_input, init) => {
      previewSignal = init?.signal ?? undefined
      return new Promise<Response>(resolve => { resolvePreview = resolve })
    })

    await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} onClose={() => {}} onApplied={() => {}} />))
    await click('+10%')
    await click('Review changes')
    expect(previewSignal?.aborted).toBe(false)

    const input = document.querySelector('[aria-label="Buyers target VUsers"]') as HTMLInputElement
    const setNativeValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      setNativeValue?.call(input, '')
      input.dispatchEvent(new Event('input', { bubbles: true }))
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(previewSignal?.aborted).toBe(true)

    await act(async () => {
      resolvePreview?.(new Response(previewJson, { status: 200, headers: { 'Content-Type': 'application/json' } }))
      await Promise.resolve()
    })
    const applyButton = Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Apply changes') as HTMLButtonElement
    expect(applyButton.disabled).toBe(true)
  })

  it('keeps editing and Apply controls disabled while PATCH apply is in flight and blocks -5m on short groups', async () => {
    const shortRun: TestSummary = {
      ...testRun,
      duration: '3m',
      groups: [
        { ...testRun.groups[0], target_duration: '3m' },
        { ...testRun.groups[1], target_duration: '3m' },
      ],
    }
    const previewJson = JSON.stringify({
      test_id: 'run-1', decision: 'allowed', revision: 'rev-1', conflicts: [],
      impact: { scenario_duration: '3m0s', scenario_end_at: '2026-08-18T15:00:00Z', peak_vusers: 13, recommended_generators: 1 },
      groups: [
        { name: 'Buyers', current_duration: '3m0s', target_duration: '3m0s', current_vusers: 10, target_vusers: 11, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
        { name: 'Observer', current_duration: '3m0s', target_duration: '3m0s', current_vusers: 2, target_vusers: 2, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
      ],
    })
    let resolveApply: ((res: Response) => void) | null = null
    let patchCalls = 0
    vi.spyOn(globalThis, 'fetch').mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input.toString()
      if (url.includes('/runtime-adjustments/preview')) {
        return Promise.resolve(new Response(previewJson, { status: 200, headers: { 'Content-Type': 'application/json' } }))
      }
      if (url.includes('/runtime-adjustments') && init?.method === 'PATCH') {
        patchCalls += 1
        return new Promise<Response>(resolve => { resolveApply = resolve })
      }
      return Promise.resolve(new Response('{}', { status: 200 }))
    })

    await act(async () => root.render(<RuntimeAdjustmentDialog test={shortRun} onClose={() => {}} onApplied={() => {}} />))

    // -5m quick step must be disabled when selected groups are shorter than 5m.
    const minus5m = Array.from(document.querySelectorAll('button')).find(button => button.textContent === '-5m') as HTMLButtonElement
    expect(minus5m.disabled).toBe(true)

    await click('+10%')
    await click('Review changes')
    await click('Apply changes')
    expect(patchCalls).toBe(1)

    // Re-rendering while PATCH is in flight must not unlock editing or footer actions.
    await act(async () => root.render(<RuntimeAdjustmentDialog test={{ ...shortRun }} onClose={() => {}} onApplied={() => {}} />))
    const cancelBtn = Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Cancel') as HTMLButtonElement
    const applyBtn = Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Applying…') as HTMLButtonElement
    const vuserInput = document.querySelector('[aria-label="Buyers target VUsers"]') as HTMLInputElement
    expect(cancelBtn.disabled).toBe(true)
    expect(applyBtn.disabled).toBe(true)
    expect(vuserInput.disabled).toBe(true)

    await act(async () => {
      resolveApply?.(new Response(previewJson, { status: 200, headers: { 'Content-Type': 'application/json' } }))
      await Promise.resolve()
    })
  })

  it('aborts superseded preview and blocks Apply if draft changes to a different valid value before preview resolves, and clears stale error on edit', async () => {
    const stalePreviewJson = JSON.stringify({
      test_id: 'run-1', decision: 'allowed', revision: 'rev-stale', conflicts: [],
      impact: { scenario_duration: '10m0s', scenario_end_at: '2026-08-18T15:00:00Z', peak_vusers: 13, recommended_generators: 1 },
      groups: [
        { name: 'Buyers', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 10, target_vusers: 11, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
        { name: 'Observer', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 2, target_vusers: 2, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
      ],
    })
    let resolveFirst: ((res: Response) => void) | null = null
    let rejectFirst: ((err: unknown) => void) | null = null
    let firstSignal: AbortSignal | undefined
    let previewCalls = 0
    vi.spyOn(globalThis, 'fetch').mockImplementation((_input, init) => {
      previewCalls += 1
      if (previewCalls === 1) {
        return Promise.reject(new Error('Network offline'))
      }
      if (previewCalls === 2) {
        firstSignal = init?.signal ?? undefined
        return new Promise<Response>((resolve, reject) => {
          resolveFirst = resolve
          rejectFirst = reject
        })
      }
      return Promise.resolve(new Response(stalePreviewJson, { status: 200, headers: { 'Content-Type': 'application/json' } }))
    })

    await act(async () => root.render(<RuntimeAdjustmentDialog test={testRun} onClose={() => {}} onApplied={() => {}} />))
    await click('+10%')
    await click('Review changes')
    expect(document.body.textContent).toContain('Network offline')

    // Changing to a valid value and back to baseline clears the stale error.
    await click('Reset')
    expect(document.body.textContent).not.toContain('Network offline')

    // Start a preview for 11 VUsers, then immediately edit to 15 VUsers while in flight.
    await click('+10%')
    await click('Review changes')
    expect(firstSignal?.aborted).toBe(false)

    const input = document.querySelector('[aria-label="Buyers target VUsers"]') as HTMLInputElement
    const setNativeValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      setNativeValue?.call(input, '15')
      input.dispatchEvent(new Event('input', { bubbles: true }))
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(firstSignal?.aborted).toBe(true)

    await act(async () => {
      resolveFirst?.(new Response(stalePreviewJson, { status: 200, headers: { 'Content-Type': 'application/json' } }))
      rejectFirst?.(new DOMException('Aborted', 'AbortError'))
      await Promise.resolve()
    })
    const applyBtn = Array.from(document.querySelectorAll('button')).find(button => button.textContent === 'Apply changes') as HTMLButtonElement
    expect(applyBtn.disabled).toBe(true)
  })

  it('normalizes goalMode requests to immediate without ramp_duration and hides group menus without scriptId', async () => {
    const goalRun: TestSummary = {
      ...testRun,
      scenario_mode: 'goal_oriented',
      groups: [
        { name: 'Buyers', protocol: 'http', script_id: '', script_name: 'Buyers', vusers: 10, target_duration: '10m' },
      ],
    }
    const goalPreviewJson = JSON.stringify({
      test_id: 'run-1', decision: 'allowed', revision: 'rev-goal-1', conflicts: [],
      impact: { scenario_duration: '10m0s', scenario_end_at: '2026-08-18T15:00:00Z', peak_vusers: 15, recommended_generators: 1 },
      groups: [
        { name: 'Buyers', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 10, target_vusers: 10, target_tps: 55, runtime_state: 'running', effective_end_at: '2026-08-18T15:00:00Z' },
      ],
    })
    const bodies: string[] = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (_input, init) => {
      if (typeof init?.body === 'string') bodies.push(init.body)
      return new Response(goalPreviewJson, { status: 200, headers: { 'Content-Type': 'application/json' } })
    })

    await act(async () => root.render(
      <RuntimeAdjustmentDialog
        test={goalRun}
        initialTransition="gradual"
        initialRampDuration="0s"
        onEditScript={() => {}}
        onClose={() => {}}
        onApplied={() => {}}
      />,
    ))
    // Without onOpenGroupSettings or a group script_id, no menu trigger or empty role="menu" renders.
    expect(document.querySelector('button.command-group-name')).toBeNull()
    expect(document.querySelector('[role="menu"]')).toBeNull()

    const tpsInput = document.querySelector('[aria-label="Buyers target TPS"]') as HTMLInputElement
    const setNativeValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      setNativeValue?.call(tpsInput, '55')
      tpsInput.dispatchEvent(new Event('input', { bubbles: true }))
      tpsInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Review changes')
    await click('Apply changes')

    expect(bodies.length).toBeGreaterThanOrEqual(2)
    for (const raw of bodies) {
      const parsed = JSON.parse(raw) as Record<string, unknown>
      expect(parsed.transition).toBe('immediate')
      expect(parsed.transition).toBe('immediate')
      expect(parsed.ramp_duration).toBeUndefined()
    }
  })

  it('normalizes goalMode prototype/safe_proposal transitions to immediate, resets on test.id change, and leaves Escape untouched when CommandGroupActionsMenu is empty', async () => {
    const goalProtoRun: TestSummary = {
      ...testRun,
      id: 'goal-proto-1',
      scenario_mode: 'goal_oriented',
      groups: [
        { name: 'Buyers', protocol: 'http', script_id: 's1', script_name: 'Buyers', vusers: 10, target_duration: '10m' },
      ],
    }
    const onApplied = vi.fn()
    await act(async () => root.render(
      <RuntimeAdjustmentDialog
        test={goalProtoRun}
        prototypeMode
        initialTransition="gradual"
        initialRampDuration="2m"
        onApplied={onApplied}
        onClose={() => {}}
      />,
    ))
    const tpsInput = document.querySelector('[aria-label="Buyers target TPS"]') as HTMLInputElement
    const setNativeValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      setNativeValue?.call(tpsInput, '25')
      tpsInput.dispatchEvent(new Event('input', { bubbles: true }))
      tpsInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Apply changes')
    expect(onApplied).toHaveBeenCalledWith(expect.anything(), 'immediate')

    // Live goalMode useSafeMaximum also strips ramp_duration / gradual transition even when safe_proposal omits transition.
    const blockedGoalJson = JSON.stringify({
      test_id: 'goal-live-1', decision: 'blocked', revision: 'rev-b1', conflicts: [{ code: 'cap', message: 'Cap hit' }],
      impact: { scenario_duration: '10m0s', scenario_end_at: '2026-08-18T15:00:00Z', peak_vusers: 20, recommended_generators: 2 },
      groups: [{ name: 'Buyers', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 10, target_vusers: 20, target_tps: 99, runtime_state: 'running' }],
      safe_proposal: {
        groups: [{ name: 'Buyers', target_duration: '10m0s', target_tps: 40 }],
        ramp_duration: '3m',
      },
    })
    const safeOkJson = JSON.stringify({
      test_id: 'goal-live-1', decision: 'allowed', revision: 'rev-s1', conflicts: [],
      impact: { scenario_duration: '10m0s', scenario_end_at: '2026-08-18T15:00:00Z', peak_vusers: 12, recommended_generators: 1 },
      groups: [{ name: 'Buyers', current_duration: '10m0s', target_duration: '10m0s', current_vusers: 10, target_vusers: 12, target_tps: 40, runtime_state: 'running' }],
    })
    const previewBodies: Array<Record<string, unknown>> = []
    let callIdx = 0
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (_input, init) => {
      callIdx += 1
      if (typeof init?.body === 'string') previewBodies.push(JSON.parse(init.body) as Record<string, unknown>)
      return new Response(callIdx === 1 ? blockedGoalJson : safeOkJson, { status: 200, headers: { 'Content-Type': 'application/json' } })
    })
    await act(async () => root.render(
      <RuntimeAdjustmentDialog
        test={{ ...goalProtoRun, id: 'goal-live-1' }}
        initialTransition="gradual"
        initialRampDuration="2m"
        onApplied={() => {}}
        onClose={() => {}}
      />,
    ))
    const tps2 = document.querySelector('[aria-label="Buyers target TPS"]') as HTMLInputElement
    await act(async () => {
      setNativeValue?.call(tps2, '99')
      tps2.dispatchEvent(new Event('input', { bubbles: true }))
      tps2.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Review changes')
    await click('Use safe maximum')
    expect(previewBodies[previewBodies.length - 1]?.transition).toBe('immediate')
    expect(previewBodies[previewBodies.length - 1]?.ramp_duration).toBeUndefined()

    // Switching test.id resets drafts and baseline for the new run.
    const nextRun: TestSummary = {
      ...testRun,
      id: 'run-2',
      groups: [{ name: 'Search', protocol: 'http', script_id: 's2', script_name: 'Search', vusers: 42, target_duration: '12m' }],
    }
    await act(async () => root.render(<RuntimeAdjustmentDialog test={nextRun} onApplied={() => {}} onClose={() => {}} />))
    expect((document.querySelector('[aria-label="Search target VUsers"]') as HTMLInputElement)?.value).toBe('42')

    // CommandGroupActionsMenu with a non-null request but zero enabled actions must not attach Escape listeners.
    const menuClose = vi.fn()
    const windowEsc = vi.fn()
    window.addEventListener('keydown', windowEsc)
    try {
      await act(async () => root.render(
        <CommandGroupActionsMenu
          request={{ group: 'Buyers', x: 10, y: 10, anchor: null }}
          onClose={menuClose}
          onEditScript={() => {}}
        />,
      ))
      await act(async () => {
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      })
      expect(menuClose).not.toHaveBeenCalled()
      expect(windowEsc).toHaveBeenCalledTimes(1)
    } finally {
      window.removeEventListener('keydown', windowEsc)
    }
  })
})
