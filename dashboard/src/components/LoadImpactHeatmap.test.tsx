// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { MetricsHistoryPoint } from '../types'
import LoadImpactHeatmap from './LoadImpactHeatmap'

vi.mock('./LoadImpact3DHeatmap', () => ({
  default: ({ model, onSelectedCellKeyChange }: {
    model: {
      rows: Array<{
        cells: Array<{
          metric: { id: string; label: string }
          bucket: { id: string; label: string }
          sampleCount: number
        }>
      }>
    }
    onSelectedCellKeyChange: (key: string) => void
  }) => {
    const cell = model.rows
      .flatMap(row => row.cells)
      .find(candidate => candidate.sampleCount > 0)
    const key = cell ? `${cell.metric.id}:${cell.bucket.id}` : ''

    return (
      <div data-testid="mock-3d-heatmap">
        <button type="button" onClick={() => onSelectedCellKeyChange(key)}>
          Select 3D cell
        </button>
      </div>
    )
  },
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('LoadImpactHeatmap', () => {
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
  })

  it('renders metric rows only when samples exist', async () => {
    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          points={[
            point('10:00:00', 5, { avgMs: 100, tps: 3, p95: 130 }),
            point('10:00:01', 10, { avgMs: 140, tps: 4, p95: 180, cpuProcess: 22 }),
          ]}
        />,
      )
    })

    expect(container.textContent).toContain('Load impact')
    expect(container.textContent).toContain('5 VUsers')
    expect(container.textContent).toContain('10 VUsers')
    expect(rowLabels()).toContain('ART (ms)')
    expect(rowLabels()).toContain('P95 (ms)')
    expect(rowLabels()).toContain('TPS')
    expect(rowLabels()).toContain('Load generator CPU (%)')
    expect(rowLabels()).not.toContain('Load generator memory (MB)')
  })

  it('configures displayed metrics and VUser load points', async () => {
    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          points={[
            point('10:00:00', 5, { avgMs: 100, tps: 3, p95: 130, cpuProcess: 18 }),
            point('10:00:01', 10, { avgMs: 140, tps: 4, p95: 180, cpuProcess: 22 }),
            point('10:00:02', 15, { avgMs: 160, tps: 5, p95: 220, cpuProcess: 28 }),
          ]}
        />,
      )
    })

    expect(rowLabels()).toContain('TPS')
    expect(bucketLabels()).toContain('10 VUsers')

    const configureButton = buttonByText('Configure map')
    await act(async () => {
      configureButton?.click()
    })

    expect(document.body.textContent).toContain('Heatmap configuration')

    const tpsCheckbox = document.body.querySelector<HTMLInputElement>('input[value="tps"]')
    const tenVusersCheckbox = document.body.querySelector<HTMLInputElement>('input[value="vusers-10"]')
    expect(tpsCheckbox?.checked).toBe(true)
    expect(tenVusersCheckbox?.checked).toBe(true)

    await act(async () => {
      tpsCheckbox?.click()
      tenVusersCheckbox?.click()
    })

    expect(rowLabels()).not.toContain('TPS')
    expect(bucketLabels()).not.toContain('10 VUsers')
    expect(container.textContent).toContain('3/4 metrics')
    expect(container.textContent).toContain('2/3 loads')
  })

  it('opens an anchored PopoverLayer, closes on Escape, and restores the Configure map trigger', async () => {
    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          points={[
            point('10:00:00', 5, { avgMs: 100, tps: 3 }),
            point('10:00:01', 10, { avgMs: 140, tps: 4 }),
          ]}
        />,
      )
    })

    const configureButton = buttonByText('Configure map')
    configureButton?.focus()
    await act(async () => configureButton?.click())
    await flushFocus()

    const popover = document.body.querySelector<HTMLElement>('.ux-popover-layer .load-impact-config-popover')
    const closeButton = popover?.querySelector<HTMLButtonElement>('button[aria-label="Close"]')
    expect(popover).not.toBeNull()
    expect(document.activeElement).toBe(closeButton)

    await act(async () => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(document.body.querySelector('.load-impact-config-popover')).toBeNull()
    expect(document.activeElement).toBe(configureButton)
  })

  it('sorts heatmap rows by every column without ranking mixed-unit values by default', async () => {
    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          points={[
            point('10:00:00', 5, { avgMs: 100, tps: 3, p95: 130, cpuProcess: 18 }),
            point('10:00:01', 10, { avgMs: 140, tps: 4, p95: 180, cpuProcess: 22 }),
          ]}
        />,
      )
    })

    expect(rowLabels()[0]).toBe('ART (ms)')

    expect(sortButtonByLabel('5 VUsers')).not.toBeNull()

    await act(async () => {
      sortButtonByLabel('Metric')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(rowLabels().slice(0, 4)).toEqual(['ART (ms)', 'Load generator CPU (%)', 'P95 (ms)', 'TPS'])

    await act(async () => {
      sortButtonByLabel('5 VUsers')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(rowLabels()[0]).toBe('P95 (ms)')
    expect(sortButtonByLabel('5 VUsers')?.closest('th')?.getAttribute('aria-sort')).toBe('descending')
  })

  it('highlights the matching metric row and VUser load column on cell hover and focus', async () => {
    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          points={[
            point('10:00:00', 5, { avgMs: 100, tps: 3, p95: 130, cpuProcess: 18 }),
            point('10:00:01', 10, { avgMs: 140, tps: 4, p95: 180, cpuProcess: 22 }),
          ]}
        />,
      )
    })

    const p95AtTenVusers = container.querySelector<HTMLButtonElement>('button[aria-label^="P95 at 10 VUsers"]')
    expect(p95AtTenVusers).not.toBeNull()

    await act(async () => {
      p95AtTenVusers?.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })

    expect(activeRowHeader()?.textContent).toContain('P95')
    expect(activeColumnHeader()?.textContent).toContain('10 VUsers')
    expect(p95AtTenVusers?.closest('td')?.className).toContain('load-impact-cell-row-context')
    expect(p95AtTenVusers?.closest('td')?.className).toContain('load-impact-cell-column-context')

    await act(async () => {
      p95AtTenVusers?.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }))
    })

    expect(activeRowHeader()).toBeNull()
    expect(activeColumnHeader()).toBeNull()

    await act(async () => {
      p95AtTenVusers?.focus()
    })

    expect(activeRowHeader()?.textContent).toContain('P95')
    expect(activeColumnHeader()?.textContent).toContain('10 VUsers')

    await act(async () => {
      p95AtTenVusers?.blur()
    })

    expect(activeRowHeader()).toBeNull()
    expect(activeColumnHeader()).toBeNull()
  })

  it('opens the data point table and notifies onCellInspect when a populated heatmap cell is selected', async () => {
    const onCellInspect = vi.fn()
    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          onCellInspect={onCellInspect}
          points={[
            point('10:00:00', 5, { timestampMs: Date.parse('2026-05-12T20:00:00Z'), avgMs: 100, tps: 3, p95: 130, errorPct: 1, cpuProcess: 18, memProcess: 256 }),
            point('10:00:01', 5, { timestampMs: Date.parse('2026-05-12T20:00:01Z'), avgMs: 140, tps: 4, p95: 180, errorPct: 2, cpuProcess: 22, memProcess: 300 }),
          ]}
        />,
      )
    })

    const artButton = container.querySelector<HTMLButtonElement>('button[aria-label^="ART at 5 VUsers"]')
    expect(artButton).not.toBeNull()

    await act(async () => {
      artButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onCellInspect).toHaveBeenCalledWith(expect.objectContaining({
      cellKey: 'avgMs:vusers-5',
      points: expect.arrayContaining([expect.objectContaining({ value: 100 })]),
    }))
    expect(container.querySelector('.load-impact-detail')?.textContent).toContain('ART at 5 VUsers')
    expect(container.querySelector('.load-impact-detail')?.textContent).toContain('2 telemetry intervals')
    expect(container.querySelector('.load-impact-detail')?.textContent).toContain('Mean interval ART')
    expect(container.querySelector('.load-impact-detail')?.textContent).toContain('120 ms')
    expect(container.querySelector('.load-impact-detail-table')?.textContent).toContain('100 ms')
    expect(container.querySelector('.load-impact-detail-table')?.textContent).toContain('140 ms')
    expect(container.querySelector('.load-impact-detail-table')?.textContent).toContain('— / —')
    expect(container.querySelector('.load-impact-detail-table')?.textContent).not.toContain('n/a')

    const detailTable = container.querySelector<HTMLTableElement>('.load-impact-detail-table')
    expect(detailTable?.tHead?.rows[0].cells.length).toBe(detailTable?.tBodies[0].rows[0].cells.length)

    const timestampSortButton = Array.from(detailTable?.querySelectorAll<HTMLButtonElement>('thead button') || [])
      .find(button => button.textContent?.includes('Timestamp'))
    await act(async () => {
      timestampSortButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      timestampSortButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(timestampSortButton?.closest('th')?.getAttribute('aria-sort')).toBe('descending')
    expect(detailTable?.tBodies[0].rows[0].cells[2].textContent).toBe('140 ms')
  })

  it('shows loading and empty states without claiming data exists', async () => {
    await act(async () => {
      root.render(<LoadImpactHeatmap points={[]} loading />)
    })

    expect(container.textContent).toContain('Loading load impact samples')

    await act(async () => {
      root.render(<LoadImpactHeatmap points={[]} emptyMessage="No load-impact data yet." />)
    })

    expect(container.textContent).toContain('No load-impact data yet.')
  })

  it('switches to 3D mode and keeps cell selection wired to the detail table', async () => {
    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          points={[
            point('10:00:00', 5, { avgMs: 100, tps: 3, p95: 130 }),
            point('10:00:01', 10, { avgMs: 140, tps: 4, p95: 180 }),
          ]}
        />,
      )
    })

    const tab3d = buttonByText('3D')
    expect(tab3d).not.toBeNull()

    await act(async () => {
      tab3d?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const viewGroup = container.querySelector('[role="group"][aria-label="Load impact view mode"]')
    expect(viewGroup).not.toBeNull()
    expect(container.querySelector('[data-testid="mock-3d-heatmap"]')).not.toBeNull()
    expect(container.querySelector('.load-impact-table')).toBeNull()
    expect(tab3d?.getAttribute('aria-pressed')).toBe('true')

    const select3dCell = buttonByText('Select 3D cell')
    await act(async () => {
      select3dCell?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.load-impact-detail')?.textContent).toContain('ART at 5 VUsers')
    expect(container.querySelector('.load-impact-detail')?.textContent).toContain('1 telemetry interval')
  })

  it('explains relative scale via FieldHelpTip and treats a constant metric as no variation', async () => {
    await act(async () => {
      root.render(<LoadImpactHeatmap points={[point('10:00:00', 5, { avgMs: 100, errorPct: 0 })]} />)
    })

    expect(container.textContent).toContain('One observed load level')
    expect(container.textContent).toContain('No variation · 1 telemetry interval')

    const helpTrigger = container.querySelector<HTMLButtonElement>('button[aria-label="About load impact"]')
    expect(helpTrigger).not.toBeNull()
    await act(async () => {
      helpTrigger?.click()
    })
    expect(document.body.textContent).toContain('Each metric uses its own observed range')
  })

  it('offers a key operator metrics preset in configuration', async () => {
    await act(async () => {
      root.render(
        <LoadImpactHeatmap points={[
          point('10:00:00', 5, { avgMs: 100, p50: 90, p90: 110, p95: 120, p99: 130, tps: 3, errorPct: 1, cpuProcess: 18, memProcess: 256 }),
        ]} />,
      )
    })

    await act(async () => buttonByText('Configure map')?.click())
    await act(async () => buttonByText('Key operator metrics')?.click())

    expect(document.body.querySelector<HTMLInputElement>('input[value="p50"]')?.checked).toBe(false)
    expect(document.body.querySelector<HTMLInputElement>('input[value="p95"]')?.checked).toBe(true)
    expect(document.body.querySelector<HTMLInputElement>('input[value="memProcess"]')?.checked).toBe(true)
  })

  it('renders the cell distribution graph, cross-filters intervals on bin click, and steps across loads', async () => {
    const onCellInspect = vi.fn()
    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          variant="graph-card"
          runId="run-42"
          onCellInspect={onCellInspect}
          points={[
            point('10:00:00', 5, { avgMs: 90, tps: 4 }),
            point('10:00:01', 5, { avgMs: 95, tps: 4 }),
            point('10:00:02', 5, { avgMs: 100, tps: 4 }),
            point('10:00:03', 5, { avgMs: 105, tps: 4 }),
            point('10:00:04', 5, { avgMs: 110, tps: 4 }),
            point('10:00:05', 5, { avgMs: 140, tps: 4 }),
            point('10:00:06', 10, { avgMs: 180, tps: 6 }),
            point('10:00:07', 10, { avgMs: 195, tps: 6 }),
            point('10:00:08', 10, { avgMs: 210, tps: 6 }),
          ]}
        />,
      )
    })

    const artFive = container.querySelector<HTMLButtonElement>('button[aria-label^="ART at 5 VUsers"]')!
    await act(async () => {
      artFive.click()
    })
    await flushFocus()

    expect(artFive.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('.load-impact-dist')).not.toBeNull()
    expect(container.querySelectorAll('.load-impact-detail-table tbody tr')).toHaveLength(6)

    const lastBinHit = Array.from(container.querySelectorAll<HTMLButtonElement>('.load-impact-dist-bin-hit')).pop()!
    await act(async () => {
      lastBinHit.click()
    })

    expect(container.querySelector('.load-impact-bin-filter-banner')).not.toBeNull()
    expect(container.querySelectorAll('.load-impact-detail-table tbody tr')).toHaveLength(1)
    expect(container.querySelector('.load-impact-detail-table tbody')?.textContent).toContain('140 ms')

    await act(async () => {
      buttonByText('Clear bin filter')?.click()
    })
    expect(container.querySelector('.load-impact-bin-filter-banner')).toBeNull()
    expect(container.querySelectorAll('.load-impact-detail-table tbody tr')).toHaveLength(6)

    await act(async () => {
      lastBinHit.click()
    })
    expect(container.querySelector('.load-impact-bin-filter-banner')).not.toBeNull()

    const nextLoad = container.querySelector<HTMLButtonElement>('button[aria-label="Next load"]')!
    expect(nextLoad.disabled).toBe(false)
    await act(async () => {
      nextLoad.click()
    })

    expect(container.querySelector('.load-impact-detail')?.textContent).toContain('ART at 10 VUsers')
    expect(container.querySelector('.load-impact-bin-filter-banner')).toBeNull()

    const closeDetail = container.querySelector<HTMLButtonElement>('button[aria-label="Close cell detail"]')!
    await act(async () => {
      closeDetail.click()
    })

    expect(container.querySelector('.load-impact-detail')).toBeNull()
    expect(onCellInspect).toHaveBeenLastCalledWith(null)
  })

  it('keeps filtered telemetry table rows exactly equal to each bin count on IEEE-754 decimal boundaries', async () => {
    const decimalValues = [0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7]
    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          points={decimalValues.map((val, idx) => point(`10:00:0${idx}`, 5, { errorPct: val }))}
        />,
      )
    })

    const errorCell = container.querySelector<HTMLButtonElement>('button[aria-label^="Error rate at 5 VUsers"]')!
    await act(async () => {
      errorCell.click()
    })
    await flushFocus()

    const binButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.load-impact-dist-bin-hit'))
    let sumFilteredRows = 0
    for (const button of binButtons) {
      await act(async () => {
        button.click()
      })
      const rows = container.querySelectorAll('.load-impact-detail-table tbody tr').length
      const expectedMatch = button.getAttribute('aria-label')?.match(/:\s*(\d+)\s+telemetry interval/)
      expect(expectedMatch).not.toBeNull()
      expect(rows).toBe(Number(expectedMatch![1]))
      sumFilteredRows += rows
    }
    expect(sumFilteredRows).toBe(decimalValues.length)
  })

  it('clears active bin filter on live constant transitions, clears selection on bucket eviction, and resets compare load across steps', async () => {
    const onCellInspect = vi.fn()
    const initialPoints = [
      point('10:00:00', 5, { avgMs: 90 }),
      point('10:00:01', 5, { avgMs: 100 }),
      point('10:00:02', 5, { avgMs: 110 }),
      point('10:00:03', 5, { avgMs: 120 }),
      point('10:00:04', 10, { avgMs: 140 }),
      point('10:00:05', 10, { avgMs: 150 }),
      point('10:00:06', 10, { avgMs: 160 }),
      point('10:00:07', 15, { avgMs: 200 }),
      point('10:00:08', 15, { avgMs: 215 }),
      point('10:00:09', 15, { avgMs: 230 }),
    ]
    await act(async () => {
      root.render(<LoadImpactHeatmap points={initialPoints} onCellInspect={onCellInspect} />)
    })

    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label^="ART at 5 VUsers"]')?.click()
    })
    await flushFocus()

    const compareSelect = container.querySelector<HTMLSelectElement>('.load-impact-dist-compare select')!
    await act(async () => {
      compareSelect.value = 'vusers-10'
      compareSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('.load-impact-dist-comparison-curve')).not.toBeNull()

    // Step 5 -> 10 -> 15 VUsers: compareBucketId should stay cleared rather than reviving at 15 VUsers.
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Next load"]')?.click()
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Next load"]')?.click()
    })
    expect(container.querySelector<HTMLSelectElement>('.load-impact-dist-compare select')?.value).toBe('')
    expect(container.querySelector('.load-impact-dist-comparison-curve')).toBeNull()

    // Select first bin on 15 VUsers, then stream constant values so status turns 'constant'
    const firstBin = container.querySelector<HTMLButtonElement>('.load-impact-dist-bin-hit')!
    await act(async () => {
      firstBin.click()
    })
    expect(container.querySelector('.load-impact-bin-filter-banner')).not.toBeNull()

    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          onCellInspect={onCellInspect}
          points={[
            point('10:00:10', 15, { avgMs: 200 }),
            point('10:00:11', 15, { avgMs: 200 }),
            point('10:00:12', 15, { avgMs: 200 }),
          ]}
        />,
      )
    })
    await flushFocus()
    expect(container.querySelector('.load-impact-bin-filter-banner')).toBeNull()

    // Evict the 15 VUsers bucket completely and verify it does not silently resurrect when 15 VUsers returns
    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          onCellInspect={onCellInspect}
          points={[point('10:00:13', 20, { avgMs: 250 })]}
        />,
      )
    })
    expect(container.querySelector('.load-impact-detail')).toBeNull()
    expect(onCellInspect).toHaveBeenLastCalledWith(null)

    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          onCellInspect={onCellInspect}
          points={[
            point('10:00:14', 15, { avgMs: 205 }),
            point('10:00:15', 20, { avgMs: 250 }),
          ]}
        />,
      )
    })
    expect(container.querySelector('.load-impact-detail')).toBeNull()

    // Select 15 VUsers, then drop its sampleCount to 0 via resourceSampleOnly while row/bucket remain populated
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label^="ART at 15 VUsers"]')?.click()
    })
    expect(container.querySelector('.load-impact-detail')).not.toBeNull()

    await act(async () => {
      root.render(
        <LoadImpactHeatmap
          onCellInspect={onCellInspect}
          points={[
            point('10:00:16', 15, { resourceSampleOnly: 1, cpuProcess: 25 }),
            point('10:00:17', 20, { avgMs: 250 }),
          ]}
        />,
      )
    })
    expect(container.querySelector('.load-impact-detail')).toBeNull()
    expect(container.querySelector('.load-impact-cell.selected')).toBeNull()
    expect(onCellInspect).toHaveBeenLastCalledWith(null)
  })

  function rowLabels() {
    return Array.from(container.querySelectorAll('.load-impact-table tbody th')).map(node => node.textContent)
  }

  function bucketLabels() {
    return Array.from(container.querySelectorAll('.load-impact-table thead th span')).map(node => node.textContent)
  }

  function buttonByText(text: string) {
    return Array.from(document.body.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === text) ?? null
  }

  function sortButtonByLabel(text: string) {
    return Array.from(container.querySelectorAll<HTMLButtonElement>('.load-impact-sort-header'))
      .find(button => button.textContent?.includes(text)) ?? null
  }

  function activeColumnHeader() {
    return container.querySelector<HTMLTableCellElement>('.load-impact-table thead th[data-axis-active="true"]')
  }

  function activeRowHeader() {
    return container.querySelector<HTMLTableCellElement>('.load-impact-table tbody th[data-axis-active="true"]')
  }
})

async function flushFocus() {
  await act(async () => {
    await new Promise(resolve => window.setTimeout(resolve, 0))
  })
}

function point(time: string, vusers: number, values: Partial<MetricsHistoryPoint> = {}): MetricsHistoryPoint {
  return {
    time,
    vusers,
    tps: undefined as unknown as number,
    avgMs: undefined as unknown as number,
    errorPct: undefined as unknown as number,
    p50: undefined as unknown as number,
    p90: undefined as unknown as number,
    p99: undefined as unknown as number,
    ...values,
  }
}
