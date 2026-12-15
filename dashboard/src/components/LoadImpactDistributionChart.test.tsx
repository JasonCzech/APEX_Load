// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint } from '../types'
import { buildLoadImpactModel, type LoadImpactCell, type LoadImpactRow } from './loadImpactModel'
import LoadImpactDistributionChart from './LoadImpactDistributionChart'
import { downloadBlob } from '../utils/fileUtils'

vi.mock('../utils/fileUtils', () => ({ downloadBlob: vi.fn().mockResolvedValue('saved') }))
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function makeRowAndCells(seriesByVusers: Record<number, number[]>) {
  const points: MetricsHistoryPoint[] = []
  let idx = 0
  for (const [vusersStr, values] of Object.entries(seriesByVusers)) {
    const vusers = Number(vusersStr)
    for (const value of values) {
      points.push({
        time: `10:00:${String(idx).padStart(2, '0')}`,
        timestampMs: Date.parse('2026-11-28T16:00:00Z') + idx * 1000,
        vusers,
        tps: 10,
        avgMs: value,
        errorPct: 0,
        p50: value * 0.9,
        p90: value * 1.15,
        p99: value * 1.35,
      })
      idx += 1
    }
  }
  const model = buildLoadImpactModel(points)
  const row = model.rows.find(candidate => candidate.metric.id === 'avgMs')!
  return { row, cells: row.cells }
}

describe('LoadImpactDistributionChart', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.clearAllMocks()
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

  it('renders histogram bars, smoothed KDE curve, Gaussian fit, sigma bands, rug ticks, and stats', async () => {
    const { row, cells } = makeRowAndCells({
      10: [92, 98, 102, 105, 108, 112, 115, 118, 122, 128, 145],
      20: [150, 165, 180, 195, 210, 230],
    })

    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={cells[0]}
          row={row}
          runId="run-dist-1"
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })

    expect(container.querySelector('.load-impact-dist-stats')?.textContent).toContain('Mean (μ)')
    expect(container.querySelector('.load-impact-dist-stats')?.textContent).toContain('Std dev (σ)')
    expect(container.querySelector('.load-impact-dist-stats')?.textContent).toContain('Median (P50)')
    expect(container.querySelectorAll('.load-impact-dist-bar').length).toBeGreaterThanOrEqual(5)
    expect(container.querySelector('.load-impact-dist-kde-curve path')).not.toBeNull()
    expect(container.querySelector('.load-impact-dist-gaussian-curve path')).not.toBeNull()
    expect(container.querySelector('.load-impact-dist-sigma-bands')).not.toBeNull()
    expect(container.querySelectorAll('.load-impact-dist-rug line').length).toBeGreaterThanOrEqual(11)
  })

  it('toggles overlays, switches Y-axis mode, and overlays a comparison load curve', async () => {
    const { row, cells } = makeRowAndCells({
      10: [95, 100, 104, 108, 112, 116, 120],
      20: [160, 175, 190, 205, 220, 235],
    })

    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={cells[0]}
          row={row}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })

    const kdeToggle = buttonByText('Smoothed curve')!
    const gaussianToggle = buttonByText('Gaussian fit')!
    const sigmaToggle = buttonByText('Sigma bands')!

    expect(kdeToggle.getAttribute('aria-pressed')).toBe('true')
    await act(async () => {
      kdeToggle.click()
      gaussianToggle.click()
      sigmaToggle.click()
    })

    expect(kdeToggle.getAttribute('aria-pressed')).toBe('false')
    expect(container.querySelector('.load-impact-dist-kde-curve')).toBeNull()
    expect(container.querySelector('.load-impact-dist-gaussian-curve')).toBeNull()
    expect(container.querySelector('.load-impact-dist-sigma-bands')).toBeNull()

    const densityButton = buttonByText('Density')!
    await act(async () => {
      densityButton.click()
    })
    expect(densityButton.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('.load-impact-dist-grid')?.textContent).toContain('Density')

    const compareSelect = container.querySelector<HTMLSelectElement>('select')!
    await act(async () => {
      compareSelect.value = cells[1].bucket.id
      compareSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('.load-impact-dist-comparison-curve')).not.toBeNull()
    expect(container.querySelector('.load-impact-dist-legend')?.textContent).toContain('20 VUsers')
  })

  it('supports clicking and keyboard-navigating histogram bins for cross-filtering', async () => {
    const { row, cells } = makeRowAndCells({
      10: [90, 95, 100, 105, 110, 115, 120, 125],
    })
    const onActiveBinChange = vi.fn()

    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={cells[0]}
          row={row}
          activeBinIndex={null}
          onActiveBinChange={onActiveBinChange}
        />,
      )
    })

    const binButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.load-impact-dist-bin-hit'))
    expect(binButtons.length).toBeGreaterThanOrEqual(5)

    await act(async () => {
      binButtons[1].click()
    })
    expect(onActiveBinChange).toHaveBeenCalledWith(expect.objectContaining({ index: 1 }))

    await act(async () => {
      binButtons[0].focus()
      binButtons[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(document.activeElement).toBe(binButtons[1])

    await act(async () => {
      binButtons[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }))
    })
    expect(document.activeElement).toBe(binButtons[0])

    await act(async () => {
      binButtons[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
    })
    expect(document.activeElement).toBe(binButtons[binButtons.length - 1])

    await act(async () => {
      binButtons[binButtons.length - 1].dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    })
    expect(document.activeElement).toBe(binButtons[0])

    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={cells[0]}
          row={row}
          activeBinIndex={1}
          onActiveBinChange={onActiveBinChange}
        />,
      )
    })
    onActiveBinChange.mockClear()
    await act(async () => {
      binButtons[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    })
    expect(onActiveBinChange).toHaveBeenCalledTimes(1)
    expect(onActiveBinChange).toHaveBeenCalledWith(null)
    // Escape also cleared internal focus/hover state, so once the controlled prop updates to null the tooltip stays closed.
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={cells[0]}
          row={row}
          activeBinIndex={null}
          onActiveBinChange={onActiveBinChange}
        />,
      )
    })
    expect(container.querySelector('[data-testid="load-impact-dist-tooltip"]')).toBeNull()

    // Escape also dismisses focus-only tooltips when no bin filter is selected (WCAG 1.4.13).
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={cells[0]}
          row={row}
          activeBinIndex={null}
          onActiveBinChange={onActiveBinChange}
        />,
      )
    })
    const freshBins = Array.from(container.querySelectorAll<HTMLButtonElement>('.load-impact-dist-bin-hit'))
    await act(async () => {
      freshBins[1].focus()
    })
    expect(container.querySelector('[data-testid="load-impact-dist-tooltip"]')).not.toBeNull()
    await act(async () => {
      freshBins[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(container.querySelector('[data-testid="load-impact-dist-tooltip"]')).toBeNull()
  })

  it('renders clean degenerate states without NaN path attributes for constant and sparse cells', async () => {
    const { row: constantRow, cells: constantCells } = makeRowAndCells({
      5: [100, 100, 100, 100],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={constantCells[0]}
          row={constantRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-distribution-status="constant"]')).not.toBeNull()
    expect(container.textContent).toContain('Zero variation')
    expect(container.querySelector('svg')?.innerHTML).not.toContain('NaN')

    const { row: sparseRow, cells: sparseCells } = makeRowAndCells({
      5: [110, 150],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={sparseCells[0]}
          row={sparseRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-distribution-status="sparse"]')).not.toBeNull()
    expect(container.textContent).toContain('at least 3 intervals with variation')
    expect(container.querySelector('svg')?.innerHTML).not.toContain('NaN')
  })

  it('exports binned distribution CSV and standalone SVG via ExportableChart', async () => {
    const { row, cells } = makeRowAndCells({
      15: [90, 96, 102, 108, 114, 120, 126],
    })

    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={cells[0]}
          row={row}
          runId="csi-2611"
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })

    const csvButton = container.querySelector<HTMLButtonElement>('button[aria-label*="export as CSV" i], button[aria-label*="data as CSV" i]')!
    const svgButton = container.querySelector<HTMLButtonElement>('button[aria-label*="image as SVG" i]')!

    await act(async () => {
      csvButton.click()
      svgButton.click()
    })

    expect(downloadBlob).toHaveBeenCalledTimes(2)
    const csvBlob = vi.mocked(downloadBlob).mock.calls[0][0]
    const svgBlob = vi.mocked(downloadBlob).mock.calls[1][0]
    const csvText = await readBlob(csvBlob)
    const svgText = await readBlob(svgBlob)

    expect(csvText).toContain('csi-2611')
    expect(csvText).toContain('Empirical density')
    expect(svgText).toContain('<svg')
    expect(svgText).toContain('ART distribution at 15 VUsers')

    // Constant (σ = 0) and single-sample (σ undefined) CSV exports omit Midpoint Z-score rather than emitting 0
    vi.mocked(downloadBlob).mockClear()
    const { row: constRow, cells: constCells } = makeRowAndCells({
      15: [50, 50, 50, 50],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={constCells[0]}
          row={constRow}
          runId="const-run"
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    const constCsvBtn = container.querySelector<HTMLButtonElement>('button[aria-label*="export as CSV" i], button[aria-label*="data as CSV" i]')!
    await act(async () => {
      constCsvBtn.click()
    })
    const constCsv = await readBlob(vi.mocked(downloadBlob).mock.calls[0][0])
    const constLines = constCsv.trim().split(/\r?\n/)
    expect(constLines[1]?.endsWith(',')).toBe(true)

    vi.mocked(downloadBlob).mockClear()
    const { row: singleRow, cells: singleCells } = makeRowAndCells({
      15: [125],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={singleCells[0]}
          row={singleRow}
          runId="single-run"
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    const singleCsvBtn = container.querySelector<HTMLButtonElement>('button[aria-label*="export as CSV" i], button[aria-label*="data as CSV" i]')!
    await act(async () => {
      singleCsvBtn.click()
    })
    const singleCsv = await readBlob(vi.mocked(downloadBlob).mock.calls[0][0])
    const singleLines = singleCsv.trim().split(/\r?\n/)
    expect(singleLines[1]?.endsWith(',')).toBe(true)

    // 2-sample cell with variation has valid stdDev and emits 0 Z-score at the midpoint
    vi.mocked(downloadBlob).mockClear()
    const { row: pairRow, cells: pairCells } = makeRowAndCells({
      15: [100, 140],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={pairCells[0]}
          row={pairRow}
          runId="pair-run"
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    const pairCsvBtn = container.querySelector<HTMLButtonElement>('button[aria-label*="export as CSV" i], button[aria-label*="data as CSV" i]')!
    await act(async () => {
      pairCsvBtn.click()
    })
    const pairCsv = await readBlob(vi.mocked(downloadBlob).mock.calls[0][0])
    const pairLines = pairCsv.trim().split(/\r?\n/)
    expect(pairLines[1]?.endsWith(',"0"')).toBe(true)
  })

  it('updates SVG theme palette when document data-theme changes', async () => {
    const { row, cells } = makeRowAndCells({
      15: [90, 96, 102, 108, 114, 120, 126],
    })
    const prevTheme = document.documentElement.getAttribute('data-theme')
    const prevAccent = document.documentElement.style.getPropertyValue('--accent')
    try {
      document.documentElement.style.setProperty('--accent', '#8b5cf6')

      await act(async () => {
        root.render(
          <LoadImpactDistributionChart
            cell={cells[0]}
            row={row}
            activeBinIndex={null}
            onActiveBinChange={vi.fn()}
          />,
        )
      })

      const kdeStrokeBefore = container.querySelector('.load-impact-dist-kde-curve path:last-child')?.getAttribute('stroke')
      expect(kdeStrokeBefore).toBe('#8b5cf6')

      await act(async () => {
        document.documentElement.style.setProperty('--accent', '#2563eb')
        document.documentElement.setAttribute('data-theme', 'light')
        await new Promise(resolve => window.setTimeout(resolve, 0))
      })

      const kdeStrokeAfter = container.querySelector('.load-impact-dist-kde-curve path:last-child')?.getAttribute('stroke')
      expect(kdeStrokeAfter).toBe('#2563eb')
      } finally {
      await act(async () => {
        if (prevTheme === null) document.documentElement.removeAttribute('data-theme')
        else document.documentElement.setAttribute('data-theme', prevTheme)
        if (prevAccent) document.documentElement.style.setProperty('--accent', prevAccent)
        else document.documentElement.style.removeProperty('--accent')
        await new Promise(resolve => window.setTimeout(resolve, 0))
      })
    }
  })

  it('keeps zero-constant labels inside viewBox, uses theme contrast tokens, and preserves wide-compare hit widths', async () => {
    const { row: zeroRow, cells: zeroCells } = makeRowAndCells({
      5: [0, 0, 0, 0],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={zeroCells[0]}
          row={zeroRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    const zeroLabel = container.querySelector('.load-impact-dist-degenerate text')
    expect(Number(zeroLabel?.getAttribute('x'))).toBeGreaterThanOrEqual(179)
    expect(container.querySelector('.load-impact-dist-svg > rect')?.getAttribute('width')).toBe('760')

    const { row: identicalPairRow, cells: identicalPairCells } = makeRowAndCells({
      5: [0, 0],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={identicalPairCells[0]}
          row={identicalPairRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('.load-impact-dist-stats')?.textContent).toContain('Zero spread')
    expect(container.querySelector('.load-impact-dist-stats')?.textContent).not.toContain('Single sample')
    expect(container.querySelector('.load-impact-dist-degenerate')?.textContent).toContain('(×2)')

    const { row: zeroMeanRow, cells: zeroMeanCells } = makeRowAndCells({
      5: [-10, -5, 5, 10],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={zeroMeanCells[0]}
          row={zeroMeanRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('.load-impact-dist-stats')?.textContent).toContain('Zero mean')

    const prevAccentText = document.documentElement.style.getPropertyValue('--accent-text')
    const prevChart1 = document.documentElement.style.getPropertyValue('--chart-1')
    const { row: wideRow, cells: wideCells } = makeRowAndCells({
      10: [100, 101, 102, 103, 104],
      50: [500, 4000, 12000, 25000],
    })
    try {
      document.documentElement.style.setProperty('--accent-text', '#a78bfa')
      document.documentElement.style.setProperty('--chart-1', '#895af4')
      await act(async () => {
        root.render(
          <LoadImpactDistributionChart
            cell={wideCells[0]}
            row={wideRow}
            activeBinIndex={null}
            onActiveBinChange={vi.fn()}
          />,
        )
      })
      const meanMarkerText = Array.from(container.querySelectorAll('.load-impact-dist-markers text'))
        .find(node => node.textContent === 'μ')
      expect(meanMarkerText?.getAttribute('fill')).toBe('#a78bfa')

      // Bars match LatencyDistribution flat --chart-1 bars and show floating tooltip on hover/focus without hiding the legend.
      const firstBar = container.querySelector<SVGRectElement>('.load-impact-dist-bar')!
      expect(firstBar.getAttribute('rx')).toBe('0')
      expect(firstBar.getAttribute('fill')).toBe('#895af4')

      const hitButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.load-impact-dist-bin-hit'))
      await act(async () => {
        hitButtons[0].dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      })
      const hoverTooltip = container.querySelector<HTMLElement>('[data-testid="load-impact-dist-tooltip"]')
      expect(hoverTooltip).not.toBeNull()
      expect(hoverTooltip?.textContent).toContain('Intervals')
      expect(hoverTooltip?.textContent).toContain('Z-score')
      expect(Number.parseFloat(hoverTooltip?.style.top || '999')).toBeLessThanOrEqual(248 - 78)
      expect(container.querySelector('.load-impact-dist-legend')).not.toBeNull()

      const compareSelect = container.querySelector<HTMLSelectElement>('select')!
      await act(async () => {
        compareSelect.value = wideCells[1].bucket.id
        compareSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
      const compareHitButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.load-impact-dist-bin-hit'))
      for (const btn of compareHitButtons) {
        expect(Number.parseFloat(btn.style.width)).toBeGreaterThanOrEqual(0.5)
      }
    } finally {
      await act(async () => {
        if (prevAccentText) document.documentElement.style.setProperty('--accent-text', prevAccentText)
        else document.documentElement.style.removeProperty('--accent-text')
        if (prevChart1) document.documentElement.style.setProperty('--chart-1', prevChart1)
        else document.documentElement.style.removeProperty('--chart-1')
      })
    }
  })

  it('scales Density mode accurately on high-spread cells, excludes constant siblings from Compare load, and preserves P95 pill when median is hidden', async () => {
    const { row: highSpreadRow, cells: highSpreadCells } = makeRowAndCells({
      10: [100_000, 1_500_000, 3_000_000, 5_000_000, 8_000_000, 12_000_000],
      20: [0, 0, 0, 0],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={highSpreadCells[0]}
          row={highSpreadRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })

    // Constant sibling (20 VUsers with [0,0,0,0]) must not be offered in Compare load
    expect(container.querySelector('.load-impact-dist-compare')).toBeNull()

    await act(async () => {
      buttonByText('Density')?.click()
    })
    const heights = Array.from(container.querySelectorAll<SVGRectElement>('.load-impact-dist-bar'))
      .map(rect => Number(rect.getAttribute('height')))
    expect(Math.max(...heights)).toBeGreaterThan(50)

    // Mean (97.57) and median (100) are ~4.7px apart (< 6px -> P50 hidden);
    // P95 (114) is ~26.8px from hidden P50 (< 28px) yet ~31.5px from μ (>= 28px -> P95 visible).
    const { row: markerRow, cells: markerCells } = makeRowAndCells({
      10: [0, 0, 35, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 114, 300],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={markerCells[0]}
          row={markerRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    const markerLabels = Array.from(container.querySelectorAll('.load-impact-dist-markers text')).map(n => n.textContent)
    expect(markerLabels).toContain('μ')
    expect(markerLabels).not.toContain('P50')
    expect(markerLabels).toContain('P95')
  })

  it('clears Compare load when primary cell turns constant/sparse or sibling temporarily loses variation', async () => {
    const initial = makeRowAndCells({
      10: [90, 100, 110, 120],
      20: [300, 400, 500, 600],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={initial.cells[0]}
          row={initial.row}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })

    const select = container.querySelector<HTMLSelectElement>('.load-impact-dist-compare select')!
    await act(async () => {
      select.value = 'vusers-20'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('.load-impact-dist-comparison-curve')).not.toBeNull()
    expect(container.querySelector('.report-chart-note')?.textContent).toContain('Overlays 20 VUsers')

    // Sibling 20 VUsers temporarily drops to constant: comparison clears and stays cleared when variation returns
    const siblingConst = makeRowAndCells({
      10: [90, 100, 110, 120],
      20: [400, 400, 400],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={siblingConst.cells[0]}
          row={siblingConst.row}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('.load-impact-dist-comparison-curve')).toBeNull()
    expect(container.querySelector('.report-chart-note')).toBeNull()

    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={initial.cells[0]}
          row={initial.row}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector<HTMLSelectElement>('.load-impact-dist-compare select')?.value).toBe('')
    expect(container.querySelector('.load-impact-dist-comparison-curve')).toBeNull()

    // Select 20 VUsers again, then transition primary 10 VUsers to constant: note and domain distortion disappear
    await act(async () => {
      const nextSelect = container.querySelector<HTMLSelectElement>('.load-impact-dist-compare select')!
      nextSelect.value = 'vusers-20'
      nextSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('.load-impact-dist-comparison-curve')).not.toBeNull()

    const primaryConst = makeRowAndCells({
      10: [100, 100, 100],
      20: [300, 400, 500, 600],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={primaryConst.cells[0]}
          row={primaryConst.row}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('.report-chart-note')).toBeNull()
    expect(container.querySelector('[data-distribution-status="constant"]')).not.toBeNull()

    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={initial.cells[0]}
          row={initial.row}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector<HTMLSelectElement>('.load-impact-dist-compare select')?.value).toBe('')
    expect(container.querySelector('.load-impact-dist-comparison-curve')).toBeNull()
  })

  it('prevents sigma-band label overlap under narrow clusters and formats huge Density ticks compactly', async () => {
    const { row: sigmaRow, cells: sigmaCells } = makeRowAndCells({
      10: [495, 498, 500, 502, 505],
      100: [450, 800, 1500, 2800],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={sigmaCells[0]}
          row={sigmaRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    const compareSelect = container.querySelector<HTMLSelectElement>('.load-impact-dist-compare select')!
    await act(async () => {
      compareSelect.value = 'vusers-100'
      compareSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const sigmaXs = Array.from(container.querySelectorAll('.load-impact-dist-sigma-bands text'))
      .map(node => Number(node.getAttribute('x')))
      .sort((a, b) => a - b)
    for (let i = 1; i < sigmaXs.length; i += 1) {
      expect(sigmaXs[i] - sigmaXs[i - 1]).toBeGreaterThanOrEqual(26)
    }

    const { row: jitterRow, cells: jitterCells } = makeRowAndCells({
      10: [29, 29, 28.999999999999996],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={jitterCells[0]}
          row={jitterRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    await act(async () => {
      buttonByText('Density')?.click()
    })
    const yTickTexts = Array.from(container.querySelectorAll('.load-impact-dist-grid text'))
      .map(node => node.textContent || '')
      .filter(text => text !== 'Density')
    expect(yTickTexts.some(text => text.includes('e+'))).toBe(true)
    for (const text of yTickTexts) {
      expect(text.length).toBeLessThanOrEqual(8)
    }

    const { row: extremeRow, cells: extremeCells } = makeRowAndCells({
      10: [-1e308, 0, 1e308],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={extremeCells[0]}
          row={extremeRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-distribution-status="distribution"]')).not.toBeNull()
    expect(container.querySelector('svg')?.innerHTML).not.toContain('NaN')
    expect(container.querySelector('svg')?.innerHTML).not.toContain('Infinity')

    const { row: cancelRow, cells: cancelCells } = makeRowAndCells({
      10: [-1e308, 1e308, 1],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={cancelCells[0]}
          row={cancelRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.textContent).not.toContain('CV Infinity%')
    expect(container.textContent).toContain('High dispersion')

    const { row: tinyRow, cells: tinyCells } = makeRowAndCells({
      10: [0, 2.4e-309, 4.8e-309],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={tinyCells[0]}
          row={tinyRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    await act(async () => {
      buttonByText('Density')?.click()
    })
    expect(container.querySelector('svg')?.innerHTML).not.toContain('NaN')
    expect(container.querySelector('svg')?.innerHTML).not.toContain('Infinity')
    const tinyTicks = Array.from(container.querySelectorAll('.load-impact-dist-grid text'))
      .map(node => node.textContent || '')
      .filter(text => text !== 'Density')
    expect(tinyTicks.some(text => text !== '0')).toBe(true)

    const { row: minValRow, cells: minValCells } = makeRowAndCells({
      10: [0, 0, Number.MIN_VALUE],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={minValCells[0]}
          row={minValRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-distribution-status="distribution"]')).not.toBeNull()
    expect(container.querySelector('svg')?.innerHTML).not.toContain('NaN')
    expect(container.querySelector('svg')?.innerHTML).not.toContain('Infinity')
    const minValTicks = Array.from(container.querySelectorAll('.load-impact-dist-grid text'))
      .map(node => node.textContent || '')
      .filter(text => text !== 'Intervals')
    for (const tick of minValTicks) {
      expect(tick.length).toBeLessThanOrEqual(8)
    }

    const { row: ulpRow, cells: ulpCells } = makeRowAndCells({
      10: [1e16, 1e16, 1e16 + 2],
    })
    await act(async () => {
      root.render(
        <LoadImpactDistributionChart
          cell={ulpCells[0]}
          row={ulpRow}
          activeBinIndex={null}
          onActiveBinChange={vi.fn()}
        />,
      )
    })
    const hitButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.load-impact-dist-bin-hit'))
    expect(hitButtons.length).toBeGreaterThan(0)
    for (const btn of hitButtons) {
      expect(parseFloat(btn.style.width)).toBeGreaterThan(0)
    }
  })

  it('dismisses hover-only tooltip on Escape without bin focus and attaches ResizeObserver when samples arrive after an empty mount', async () => {
    const emptyCell: LoadImpactCell = {
      metric: { id: 'latency_avg', key: 'avgMs', label: 'Response Time', unit: 'ms', category: 'performance' },
      bucket: { id: 'b0', label: '0–10 VUsers', minVusers: 0, maxVusers: 10, exact: false, sampleCount: 0 },
      sampleCount: 0,
      intensity: 0,
      points: [],
    }
    const emptyRow: LoadImpactRow = {
      metric: emptyCell.metric,
      cells: [emptyCell],
    }

    const originalResizeObserver = globalThis.ResizeObserver
    let observedCount = 0
    let triggerResize: (() => void) | null = null
    class MockResizeObserver {
      private cb: () => void
      constructor(cb: () => void) {
        this.cb = cb
        triggerResize = cb
      }
      observe() {
        observedCount += 1
      }
      unobserve() {}
      disconnect() {}
    }
    globalThis.ResizeObserver = MockResizeObserver as unknown as typeof ResizeObserver

    try {
      await act(async () => {
        root.render(
          <LoadImpactDistributionChart
            cell={emptyCell}
            row={emptyRow}
            activeBinIndex={null}
            onActiveBinChange={vi.fn()}
          />,
        )
      })
      expect(observedCount).toBe(0)
      expect(container.querySelector('.load-impact-dist-stage')).toBeNull()

      const { row, cells } = makeRowAndCells({
        10: [100, 110, 120, 130, 140, 150, 160, 180, 210, 260, 320, 410],
      })
      await act(async () => {
        root.render(
          <LoadImpactDistributionChart
            cell={cells[0]}
            row={row}
            activeBinIndex={null}
            onActiveBinChange={vi.fn()}
          />,
        )
      })
      expect(observedCount).toBe(1)

      const stage = container.querySelector<HTMLDivElement>('.load-impact-dist-stage')!
      Object.defineProperty(stage, 'getBoundingClientRect', {
        configurable: true,
        value: () => ({ width: 320, height: 140, top: 0, left: 0, right: 320, bottom: 140 }),
      })
      await act(async () => {
        triggerResize?.()
      })

      const binHits = Array.from(container.querySelectorAll<HTMLButtonElement>('.load-impact-dist-bin-hit'))
      const otherBtn = buttonByText('Smoothed curve')!
      otherBtn.focus()
      await act(async () => {
        binHits[0].dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      })
      const tooltip = container.querySelector<HTMLElement>('[data-testid="load-impact-dist-tooltip"]')!
      expect(tooltip).not.toBeNull()
      // Clamped inside the measured 320x140 narrow panel.
      expect(parseInt(tooltip.style.top, 10)).toBeGreaterThanOrEqual(4)
      expect(parseInt(tooltip.style.top, 10)).toBeLessThanOrEqual(62)

      await act(async () => {
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      })
      expect(container.querySelector('[data-testid="load-impact-dist-tooltip"]')).toBeNull()

      // Hovering while activeBinIndex is set and focus is elsewhere must also emit onActiveBinChange(null) once.
      const hoverEscapeSpy = vi.fn()
      await act(async () => {
        root.render(
          <LoadImpactDistributionChart
            cell={cells[0]}
            row={row}
            activeBinIndex={0}
            onActiveBinChange={hoverEscapeSpy}
          />,
        )
      })
      hoverEscapeSpy.mockClear()
      buttonByText('Smoothed curve')!.focus()
      const freshHits = Array.from(container.querySelectorAll<HTMLButtonElement>('.load-impact-dist-bin-hit'))
      await act(async () => {
        freshHits[1].dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      })
      expect(container.querySelector('[data-testid="load-impact-dist-tooltip"]')).not.toBeNull()
      await act(async () => {
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      })
      expect(hoverEscapeSpy).toHaveBeenCalledTimes(1)
      expect(hoverEscapeSpy).toHaveBeenCalledWith(null)
    } finally {
      globalThis.ResizeObserver = originalResizeObserver
    }
  })

  function buttonByText(text: string) {
    return Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes(text)) ?? null
  }
})

function readBlob(blob: Blob): Promise<string> {
  return new Promise(resolve => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.readAsText(blob)
  })
}
