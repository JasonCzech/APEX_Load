// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { downloadBlob } from '../utils/fileUtils'
import ExportableChart from './ExportableChart'
import { buildChartCSV, buildChartSVG, type ChartExportColumn } from './exportableChartUtils'

vi.mock('../utils/fileUtils', () => ({ downloadBlob: vi.fn().mockResolvedValue('saved') }))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

type Row = { time: string; value: number; note: string }
const columns: readonly ChartExportColumn<Row>[] = [
  { key: 'time', label: 'Time', value: row => row.time },
  { key: 'value', label: 'Value', value: row => row.value },
  { key: 'note', label: 'Note', value: row => row.note },
]

describe('ExportableChart', () => {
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
    vi.clearAllMocks()
  })

  it('builds bounded CSV with quoted values and a stable header', () => {
    const csv = buildChartCSV([{ time: '12:00', value: 5.5, note: 'slow, "tail"' }], columns)
    expect(csv).toBe('\uFEFF"Time","Value","Note"\r\n"12:00","5.5","slow, ""tail"""\r\n')
  })

  it('neutralizes spreadsheet formulas and enforces row and byte limits', () => {
    const csv = buildChartCSV([{ time: '=NOW()', value: 1, note: '  +cmd' }], columns)
    expect(csv).toContain("'=NOW()")
    expect(csv).toContain("'  +cmd")
    expect(() => buildChartCSV([{ time: 'a', value: 1, note: '' }], columns, { maxRows: 0 })).toThrow('row limit')
    expect(() => buildChartCSV([{ time: 'long', value: 1, note: '' }], columns, { maxBytes: 8 })).toThrow('byte limit')
  })

  it('adds accessible title and description to exported SVG', () => {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    svg.innerHTML = '<path d="M0 0"/>'
    const serialized = buildChartSVG(svg, 'Latency', 'P95 latency over time')
    expect(serialized).toContain('<title>Latency</title>')
    expect(serialized).toContain('<desc>P95 latency over time</desc>')
    expect(serialized).toContain('aria-label="P95 latency over time"')
		expect(() => buildChartSVG(svg, 'Latency', 'P95 latency over time', 8)).toThrow('byte limit')
  })

  it('resolves chained CSS aliases, nested var() fallbacks, and CSS fill: none in exported SVGs', () => {
    document.documentElement.style.setProperty('--accent', '#2563eb')
    document.documentElement.style.setProperty('--accent-text', 'var(--accent)')
    document.documentElement.style.setProperty('--chart-6', '#7c3aed')
    document.documentElement.style.setProperty('--phase-dns', 'var(--chart-6, #0d9488)')
    const styleEl = document.createElement('style')
    styleEl.textContent = '.test-stroke-only { fill: none; }'
    document.head.appendChild(styleEl)
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    svg.innerHTML = [
      '<defs><linearGradient id="g"><stop offset="0%" stop-color="var(--missing-outer, var(--phase-dns, var(--chart-6)))" stop-opacity="var(--missing-op, 0.25)"/></linearGradient></defs>',
      '<path class="test-stroke-only" stroke="var(--accent-text)" d="M0 0 L10 10" />',
    ].join('')
    document.body.appendChild(svg)

    try {
      const serialized = buildChartSVG(svg, 'ChainedVars', 'Resolves nested and chained vars', undefined, {
        width: 400,
        height: 200,
        backgroundFill: 'var(--missing-bg, var(--bg-secondary, #ffffff))',
      })
      expect(serialized).toContain('stop-color="#7c3aed"')
      expect(serialized).toContain('stop-opacity="0.25"')
      expect(serialized).toContain('stroke="#2563eb"')
      expect(serialized).toMatch(/fill:\s*(?:none|rgba\(0,\s*0,\s*0,\s*0\))/)
      expect(serialized).not.toContain('var(')

      // Cyclic CSS variables must terminate safely and be stripped by buildChartSVG.
      document.documentElement.style.setProperty('--cycle-a', 'var(--cycle-b)')
      document.documentElement.style.setProperty('--cycle-b', 'var(--cycle-a)')
      svg.querySelector('path')!.setAttribute('stroke', 'var(--cycle-a)')
      const cyclicSvg = buildChartSVG(svg, 'CyclicVars', 'Strips unresolvable cyclic vars')
      expect(cyclicSvg).not.toContain('var(')
      expect(cyclicSvg).not.toContain('--cycle-a')
    } finally {
      svg.remove()
      styleEl.remove()
      for (const name of ['--accent', '--accent-text', '--chart-6', '--phase-dns', '--cycle-a', '--cycle-b']) {
        document.documentElement.style.removeProperty(name)
      }
    }
  })

  it('owns screen-reader description styling without a report stylesheet or a global hiding rule', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const stylesheet = document.createElement('style')
    stylesheet.textContent = readFileSync(`${cwd}/src/components/ExportableChart.css`, 'utf8') as string
    document.head.appendChild(stylesheet)
    const unrelated = document.createElement('p')
    unrelated.className = 'sr-only'
    document.body.appendChild(unrelated)
    const description = `Dataset comparison. ${JSON.stringify({ selection: 'x'.repeat(2048) })}`
    try {
      await act(async () => root.render(
        <ExportableChart hideCaption definitionId="comparison" title="Dataset comparison" description={description} rows={[]} columns={columns}>
          <svg width="640" height="320" />
        </ExportableChart>,
      ))
      const figure = container.querySelector('figure')!
      const retainedDescription = figure.querySelector<HTMLElement>(':scope > .sr-only')!
      expect(retainedDescription.textContent).toBe(description)
      expect(figure.getAttribute('aria-label')).toBe(description)
      expect(retainedDescription.getAttribute('aria-hidden')).not.toBe('true')
      const style = getComputedStyle(retainedDescription)
      expect(style.position).toBe('absolute')
      expect(style.width).toBe('1px')
      expect(style.height).toBe('1px')
      expect(style.overflow).toBe('hidden')
      expect(style.clip).toBe('rect(0px, 0px, 0px, 0px)')
      expect(getComputedStyle(unrelated).position).not.toBe('absolute')
      expect(getComputedStyle(unrelated).width).not.toBe('1px')
    } finally {
      unrelated.remove()
      stylesheet.remove()
    }
  })

  it('downloads definition-derived CSV and SVG filenames', async () => {
    const rows = [{ time: '12:00', value: 5.5, note: 'tail' }]
    await act(async () => {
      root.render(
        <ExportableChart definitionId="p95" title="Response Time (P95)" description="P95 latency over time" rows={rows} columns={columns}>
          <svg width="640" height="320"><path d="M0 0" /></svg>
        </ExportableChart>,
      )
    })
    const csv = container.querySelector<HTMLButtonElement>('button[aria-label="Export Response Time (P95) data as CSV"]')!
    const svg = container.querySelector<HTMLButtonElement>('button[aria-label="Export Response Time (P95) image as SVG"]')!
    await act(async () => csv.click())
    await act(async () => svg.click())

    expect(downloadBlob).toHaveBeenNthCalledWith(1, expect.any(Blob), 'response-time-p95-p95.csv')
    expect(downloadBlob).toHaveBeenNthCalledWith(2, expect.any(Blob), 'response-time-p95-p95.svg')
    expect(container.querySelector('figure')?.getAttribute('aria-label')).toBe('P95 latency over time')
  })
})
