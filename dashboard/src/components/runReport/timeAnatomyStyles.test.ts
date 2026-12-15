import { beforeAll, describe, expect, it } from 'vitest'

import { ANATOMY_SEGMENT_COLORS } from './charts/anatomyStackModel'
import { NO_RESPONSE_COMPONENT, PHASE_COMPONENTS } from './charts/phaseHistogramModel'
import { TIMELINE_GRAPHS } from './timelineGraphModel'
import { resolveLaneSeries } from './timelineLaneSeries'

// jsdom does no layout or cascade, so the measurable parts of TimeAnatomy.css
// are checked against the source: the phase palette per theme and the rules
// that keep long names inside the panel at phone width.
let anatomyCss = ''
let chartsCss = ''
let themeCss = ''
beforeAll(async () => {
  // @ts-expect-error node:fs is available in the Vitest runtime.
  const { readFileSync } = await import('node:fs')
  anatomyCss = readFileSync(new URL('./TimeAnatomy.css', import.meta.url), 'utf8') as string
  chartsCss = readFileSync(new URL('./charts/charts.css', import.meta.url), 'utf8') as string
  themeCss = readFileSync(new URL('../../index.css', import.meta.url), 'utf8') as string
})

// Card surfaces as themeChartPalette.test.ts measures them.
const themes: Record<string, { selector: string; surface: string }> = {
  dark: { selector: ':root {', surface: '#0b0c12' },
  light: { selector: ":root[data-theme='light'] {", surface: '#ffffff' },
  'solarized-dark': { selector: ":root[data-theme='solarized-dark'] {", surface: '#06353f' },
  'solarized-light': { selector: ":root[data-theme='solarized-light'] {", surface: '#f0eadb' },
  'monokai-dimmed': { selector: ":root[data-theme='monokai-dimmed'] {", surface: '#252621' },
}
const TIMED_PHASES = ['dns', 'connect', 'tls', 'wait', 'receive'] as const

function block(css: string, selector: string): string {
  const start = css.indexOf(selector)
  expect(start, selector).toBeGreaterThanOrEqual(0)
  return css.slice(start, css.indexOf('}', start))
}

function luminance(hex: string) {
  const [r, g, b] = [1, 3, 5].map(index => {
    const value = parseInt(hex.slice(index, index + 2), 16) / 255
    return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const contrast = (a: string, b: string) => {
  const [high, low] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (high + 0.05) / (low + 0.05)
}

describe('time anatomy phase palette', () => {
  const slotFor = (phase: string) => {
    // The report sets the shared waterfall's tokens on its panel, its drawer and its portaled tooltip.
    const base = block(anatomyCss, '.run-report-time-anatomy,\n.run-report-anatomy-drawer,\n.wf-tooltip.rr-anatomy-tooltip {')
    return new RegExp(`--phase-${phase}:\\s*var\\(--chart-([1-6])\\b`).exec(base)?.[1] || ''
  }

  it('takes each timed phase from its own validated theme series colour', () => {
    const slots = TIMED_PHASES.map(slotFor)
    expect(slots.every(Boolean), slots.join(',')).toBe(true)
    expect(new Set(slots).size).toBe(TIMED_PHASES.length)
    // --chart-4 is red in every theme: a phase in it would read as an error.
    expect(slots).not.toContain('4')
    // No theme override may swap a timed phase back to a hand-picked colour.
    for (const phase of TIMED_PHASES) expect(anatomyCss.match(new RegExp(`--phase-${phase}:`, 'g'))).toHaveLength(1)
    // The fallback renderer's own tokens are gone with it.
    expect(anatomyCss).not.toContain('--rr-phase-')
  })

  it('uses identical phase color tokens across TimeAnatomy, TimeAnatomyStack, PhaseTimeHistogram, and Network Timing timeline', () => {
    const cssRule = block(anatomyCss, '.run-report-time-anatomy,\n.run-report-anatomy-drawer,\n.wf-tooltip.rr-anatomy-tooltip {')
    const cssToken = (phase: string) => new RegExp(`--phase-${phase}:\\s*([^;]+);`).exec(cssRule)?.[1]?.trim()

    const expected = {
      dns: 'var(--chart-6)',
      connect: 'var(--chart-3)',
      tls: 'var(--chart-1)',
      server: 'var(--chart-5)',
      download: 'var(--chart-2)',
      unsplit: 'var(--text-muted)',
    }

    expect({
      dns: cssToken('dns'),
      connect: cssToken('connect'),
      tls: cssToken('tls'),
      server: cssToken('wait'),
      download: cssToken('receive'),
      unsplit: cssToken('total'),
    }).toEqual(expected)

    expect({
      dns: ANATOMY_SEGMENT_COLORS.dns,
      connect: ANATOMY_SEGMENT_COLORS.connect,
      tls: ANATOMY_SEGMENT_COLORS.tls,
      server: ANATOMY_SEGMENT_COLORS.server,
      download: ANATOMY_SEGMENT_COLORS.download,
      unsplit: ANATOMY_SEGMENT_COLORS.unsplit,
    }).toEqual(expected)

    const histColor = (key: string) => PHASE_COMPONENTS.find(c => c.key === key)?.color
    expect({
      dns: histColor('dns'),
      connect: histColor('connect'),
      tls: histColor('tls'),
      server: histColor('server'),
      download: histColor('download'),
      unsplit: NO_RESPONSE_COMPONENT.color,
    }).toEqual(expected)

    const phasesLane = TIMELINE_GRAPHS.find(g => g.id === 'networkPhases')!
    const fullKeys = new Set(['txDnsMs', 'txConnectMs', 'txTlsMs', 'txServerMs', 'txDownloadMs', 'txNoResponseMs'])
    for (const filterMode of [false, true]) {
      const resolved = resolveLaneSeries({
        lane: phasesLane,
        metricKeys: fullKeys,
        filterMode,
        filterIsSubset: false,
        transactionScoped: false,
        slaTransactionNames: [],
      })
      expect(resolved.series.map(s => [s.key, s.color])).toEqual([
        ['txDnsMs', expected.dns],
        ['txConnectMs', expected.connect],
        ['txTlsMs', expected.tls],
        ['txServerMs', expected.server],
        ['txDownloadMs', expected.download],
        ['txNoResponseMs', expected.unsplit],
      ])
    }

    // Even when only Server + Download exist, Network Timing must keep fixed phase colors rather than shifting to --chart-1/--chart-2.
    const partialResolved = resolveLaneSeries({
      lane: phasesLane,
      metricKeys: new Set(['txServerMs', 'txDownloadMs']),
      filterMode: false,
      filterIsSubset: false,
      transactionScoped: false,
      slaTransactionNames: [],
    })
    expect(partialResolved.series.map(s => [s.key, s.color])).toEqual([
      ['txServerMs', expected.server],
      ['txDownloadMs', expected.download],
    ])
  })

  it.each(Object.entries(themes))('%s: PhaseTimeHistogram tooltip text meets WCAG AA 4.5:1 over --bg-secondary', (_, { selector }) => {
    const theme = block(themeCss, selector)
    const rowRule = block(chartsCss, '.rr-phase-tooltip-row {')
    const mixMatch = /color-mix\(in srgb,\s*var\(--phase-color.*?\)\s+(\d+)%,\s*var\(--text-primary\)\)/.exec(rowRule)
    expect(mixMatch).not.toBeNull()
    const phaseWeight = Number(mixMatch![1]) / 100
    const hexRgb = (token: string): [number, number, number] => {
      const match = new RegExp(`${token}:\\s*(#[0-9a-f]{6});`, 'i').exec(theme)
      expect(match, token).not.toBeNull()
      const hex = match![1]
      return [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16)) as [number, number, number]
    }
    const rgbLuminance = ([r, g, b]: readonly [number, number, number]) => {
      const [lr, lg, lb] = [r, g, b].map(channel => {
        const srgb = channel / 255
        return srgb <= 0.03928 ? srgb / 12.92 : ((srgb + 0.055) / 1.055) ** 2.4
      })
      return 0.2126 * lr + 0.7152 * lg + 0.0722 * lb
    }
    const rgbContrast = (a: readonly [number, number, number], b: readonly [number, number, number]) => {
      const [high, low] = [rgbLuminance(a), rgbLuminance(b)].sort((x, y) => y - x)
      return (high + 0.05) / (low + 0.05)
    }

    const bgSecondary = hexRgb('--bg-secondary')
    const textPrimary = hexRgb('--text-primary')
    const textMuted = hexRgb('--text-muted')
    const phaseRgbList = [
      ...TIMED_PHASES.map(phase => hexRgb(`--chart-${slotFor(phase)}`)),
      textMuted,
    ]
    for (const phaseRgb of phaseRgbList) {
      const mixed: [number, number, number] = [
        Math.round(phaseRgb[0] * phaseWeight + textPrimary[0] * (1 - phaseWeight)),
        Math.round(phaseRgb[1] * phaseWeight + textPrimary[1] * (1 - phaseWeight)),
        Math.round(phaseRgb[2] * phaseWeight + textPrimary[2] * (1 - phaseWeight)),
      ]
      expect(rgbContrast(mixed, bgSecondary), `contrast ${mixed.join(',')} on ${bgSecondary.join(',')}`).toBeGreaterThanOrEqual(4.5)
    }
  })

  it.each(Object.entries(themes))('%s: phases are distinct and readable on the card', (_, { selector, surface }) => {
    const theme = block(themeCss, selector)
    const colours = TIMED_PHASES.map(phase => new RegExp(`--chart-${slotFor(phase)}:\\s*(#[0-9a-f]{6});`, 'i').exec(theme)?.[1] || '')
    expect(colours.every(Boolean), colours.join(',')).toBe(true)
    expect(new Set(colours.map(colour => colour.toLowerCase())).size).toBe(TIMED_PHASES.length)
    for (const colour of colours) expect(contrast(colour, surface), colour).toBeGreaterThanOrEqual(3)
  })
})

describe('time anatomy narrow layout', () => {
  it('lets contributor and chip buttons wrap long request names', () => {
    const rule = block(anatomyCss, '.rr-anatomy-contributor,\n.rr-anatomy-chip {')
    expect(rule).toContain('max-width: 100%')
    expect(rule).toContain('min-width: 0')
    expect(rule).toContain('overflow-wrap: anywhere')
    expect(rule).toContain('white-space: normal')
  })

  it('never sizes the fact labels to an unbreakable max-content column', () => {
    const facts = block(anatomyCss, '.rr-anatomy-facts {')
    expect(facts).not.toMatch(/grid-template-columns:\s*max-content/)
    expect(block(anatomyCss, '.rr-anatomy-facts dt {')).toContain('overflow-wrap: anywhere')
    const narrow = anatomyCss.slice(anatomyCss.indexOf('@media (max-width: 640px)'))
    expect(narrow).toMatch(/\.rr-anatomy-facts \{ grid-template-columns: minmax\(0, 1fr\)/)
  })
})
