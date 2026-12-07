// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { buildCompactVUserHeatmapModel } from './runReportScopeModel'
import RunVUsersLoadFilter from './RunVUsersLoadFilter'

function setNativeValue(input: HTMLInputElement, value: string) {
  const proto = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
  proto?.set?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('RunVUsersLoadFilter', () => {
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

  it('renders deduplicated group scope pill, 1:1 thermal micro-heatmap, focus readout, and numeric inputs', async () => {
    const onChange = vi.fn()
    const baseMs = Date.parse('2026-11-28T21:00:00Z')
    const model = buildCompactVUserHeatmapModel([
      { time: '0s', timestampMs: baseMs, vusers: 1, tps: 2, avgMs: 60, errorPct: 0, p50: null, p90: null, p99: null, sampleWindowSeconds: 10 },
      { time: '10s', timestampMs: baseMs + 10_000, vusers: 5, tps: 4, avgMs: 110, errorPct: 0, p50: null, p90: null, p99: null, sampleWindowSeconds: 10 },
      { time: '20s', timestampMs: baseMs + 20_000, vusers: 10, tps: 6, avgMs: 280, errorPct: 5, p50: null, p90: null, p99: null, sampleWindowSeconds: 10 },
    ])

    await act(async () => {
      root.render(
        <RunVUsersLoadFilter
          heatmapModel={model}
          selectionGroups={{ groups: ['2611+ICD+T3'], totalGroups: 2, isSubset: true, allKnownGroups: ['2611+ICD+T3', '2611+IDWOL'] }}
          onChange={onChange}
        />,
      )
    })

    expect(container.textContent).toContain('1 of 2 groups · deduplicated')
    expect(container.textContent).toContain('Avg')

    const cols = container.querySelectorAll<HTMLButtonElement>('.run-filter-heatmap-col')
    expect(cols).toHaveLength(3)

    await act(async () => {
      cols[2].dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(container.textContent).toContain('10 VUsers')

    await act(async () => {
      cols[2].click()
    })
    expect(onChange).toHaveBeenCalledWith(10, 10)

    const minInput = container.querySelector<HTMLInputElement>('input[type="number"]')!
    await act(async () => {
      minInput.focus()
      setNativeValue(minInput, '5')
      minInput.blur()
    })
    expect(onChange).toHaveBeenCalledWith(5, 10)
  })

  it('commits numeric VUsers bounds only on blur/Enter and clamps single-field edits without moving the opposite bound', async () => {
    const onChange = vi.fn()
    const model = buildCompactVUserHeatmapModel(
      Array.from({ length: 6 }, (_, i) => ({
        time: `${i * 10}s`,
        timestampMs: i * 10000,
        vusers: i === 0 ? 1 : i * 20,
        tps: 10,
        avgMs: 100,
        p95Ms: 150,
        p50: null,
        p90: null,
        p99: null,
        errorPct: 0,
        sampleWindowSeconds: 10,
      })),
    )

    await act(async () => {
      root.render(
        <RunVUsersLoadFilter
          heatmapModel={model}
          vusersMin={10}
          vusersMax={60}
          selectionGroups={{ groups: [], isSubset: false, totalGroups: 1, allKnownGroups: ['G1'] }}
          onChange={onChange}
        />,
      )
    })

    const minInput = container.querySelector<HTMLInputElement>('input[type="number"]')!
    // Even an in-range prefix ("2") stays in draft while typing without firing onChange prematurely.
    await act(async () => {
      minInput.focus()
      setNativeValue(minInput, '2')
    })
    expect(minInput.value).toBe('2')
    expect(onChange).not.toHaveBeenCalled()

    await act(async () => {
      setNativeValue(minInput, '25')
      minInput.blur()
    })
    expect(onChange).toHaveBeenCalledWith(25, 60)

    // Entering Min above effectiveMax (60) clamps to effectiveMax rather than sliding Max upward.
    onChange.mockClear()
    await act(async () => {
      minInput.focus()
      setNativeValue(minInput, '80')
      minInput.blur()
    })
    expect(onChange).toHaveBeenCalledWith(60, 60)

    onChange.mockClear()
    await act(async () => {
      minInput.focus()
      setNativeValue(minInput, '')
      minInput.blur()
    })
    expect(onChange).toHaveBeenCalledWith(1, 60)
  })
})
