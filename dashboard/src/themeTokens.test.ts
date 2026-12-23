import { describe, expect, it } from 'vitest'

import { loadCssSources } from '../scripts/load-css-sources.mjs'
import { PHASE_SHARE_ROWS } from './components/phaseShareHeatmapModel'
import { ANATOMY_SEGMENT_COLORS } from './components/runReport/charts/anatomyStackModel'
import { NO_RESPONSE_COMPONENT, PHASE_COMPONENTS } from './components/runReport/charts/phaseHistogramModel'
import { chartConfigs, routeLatencyPhaseRows } from './components/testExecutionChartModel'

const cssFiles = await loadCssSources(new URL('.', import.meta.url))
const indexCss = cssFiles['index.css']
const pagesCss = cssFiles['components/Pages.css']

if (!indexCss || !pagesCss) {
  throw new Error('Missing dashboard theme CSS modules')
}

type RGB = [number, number, number]

function themeBlock(selector: string): string {
  const start = indexCss.indexOf(`${selector} {`)
  if (start < 0) throw new Error(`Missing theme selector ${selector}`)
  const end = indexCss.indexOf('\n}', start)
  if (end < 0) throw new Error(`Unclosed theme selector ${selector}`)
  return indexCss.slice(start, end)
}

function token(block: string, name: string): string {
  const match = block.match(new RegExp(`--${name}:\\s*(#[0-9a-fA-F]{6})`))
  if (!match) throw new Error(`Missing hexadecimal --${name} token`)
  return match[1]
}

function relativeLuminance(hex: string): number {
  const channels = hex.slice(1).match(/.{2}/g)?.map(value => Number.parseInt(value, 16) / 255) || []
  const [red, green, blue] = channels.map(value => value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4)
  return 0.2126 * red + 0.7152 * green + 0.0722 * blue
}

function contrast(left: string, right: string): number {
  const leftLuminance = relativeLuminance(left)
  const rightLuminance = relativeLuminance(right)
  return (Math.max(leftLuminance, rightLuminance) + 0.05) / (Math.min(leftLuminance, rightLuminance) + 0.05)
}

function rgb(hex: string): RGB {
  const channels = hex.slice(1).match(/.{2}/g)?.map(value => Number.parseInt(value, 16)) || []
  if (channels.length !== 3) throw new Error(`Invalid hexadecimal color ${hex}`)
  return channels as RGB
}

function rgbaToken(block: string, name: string): { color: RGB; alpha: number } {
  const match = block.match(new RegExp(`--${name}:\\s*rgba\\(\\s*(\\d+)\\s*,\\s*(\\d+)\\s*,\\s*(\\d+)\\s*,\\s*([\\d.]+)\\s*\\)`))
  if (!match) throw new Error(`Missing rgba --${name} token`)
  return {
    color: [Number(match[1]), Number(match[2]), Number(match[3])],
    alpha: Number(match[4]),
  }
}

function composite(foreground: RGB, background: RGB, alpha: number): RGB {
  return foreground.map((channel, index) => channel * alpha + background[index] * (1 - alpha)) as RGB
}

function rgbLuminance(color: RGB): number {
  const [red, green, blue] = color
    .map(channel => channel / 255)
    .map(channel => channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4)
  return 0.2126 * red + 0.7152 * green + 0.0722 * blue
}

function rgbContrast(left: RGB, right: RGB): number {
  const leftLuminance = rgbLuminance(left)
  const rightLuminance = rgbLuminance(right)
  return (Math.max(leftLuminance, rightLuminance) + 0.05) / (Math.min(leftLuminance, rightLuminance) + 0.05)
}

function hardcodedWhiteOnAccent(css: string, file: string): Array<{ file: string; selector: string }> {
  const findings: Array<{ file: string; selector: string }> = []
  const accentBackground =
    /(?:^|;)\s*background(?:-color)?\s*:\s*var\(\s*--accent(?:\s*,[^)]*)?\s*\)/i
  const hardcodedWhite =
    /(?:^|;)\s*color\s*:\s*(?:white|#fff(?:fff)?)(?=\s*(?:!important\s*)?(?:;|$))/i

  for (const match of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const declarations = match[2]
    if (!accentBackground.test(declarations) || !hardcodedWhite.test(declarations)) continue
    const selectorLines = match[1].trim().split('\n')
    const selector = selectorLines[selectorLines.length - 1]?.trim() || '<unknown>'
    findings.push({ file, selector })
  }
  return findings
}

const DYNAMIC_INLINE_CSS_VARS = new Set([
  'author-utility-requested',
  'bottom-h',
  'command-header-offset',
  'command-right-rail-max-height',
  'command-scroll-inset',
  'command-shelf-height',
  'dashboard-table-max-height',
  'dashboard-zoom',
  'dashboard-zoom-inverse',
  'drawer-width',
  'help-scroll-offset',
  'help-sidebar-max-height',
  'load-impact-alpha',
  'lr-review-header-height',
  'lr-review-navigation-height',
  'outline-level',
  'phase-color',
  'rail-footer-height',
  'rail-w',
  'room-to-pane-bottom',
  'rr-inspector-header-h',
  'section-nav-max-height',
  'settings-right-rail-max-height',
  'snapshot-preview-max-height',
  'source-map-panels-room',
  'vars-w',
  'window-end',
  'window-start',
  'workspace-table-max-height',
])

const componentSources = import.meta.glob<string>(
  ['./**/*.tsx', '!./**/*.test.tsx'],
  { query: '?raw', import: 'default', eager: true },
)

describe('dashboard theme tokens', () => {
  it('defines every CSS custom property that is used without a fallback', () => {
    const definitions = new Set<string>()
    const uses: Array<{ name: string; file: string }> = []

    Object.entries(cssFiles).forEach(([file, css]) => {
      for (const match of css.matchAll(/--([\w-]+)\s*:/g)) definitions.add(match[1])
      for (const match of css.matchAll(/var\(--([\w-]+)([^)]*)\)/g)) {
        if (!match[2].includes(',')) uses.push({ name: match[1], file })
      }
    })

    expect(uses.filter(use => !definitions.has(use.name))).toEqual([])
  })

  it('defines every CSS custom property (even with fallbacks) or explicitly documents dynamic runtime variables', () => {
    const definitions = new Set<string>()
    const undefinedUses: Array<{ name: string; file: string }> = []

    Object.entries(cssFiles).forEach(([, css]) => {
      for (const match of css.matchAll(/--([\w-]+)\s*:/g)) definitions.add(match[1])
    })

    Object.entries(cssFiles).forEach(([file, css]) => {
      for (const match of css.matchAll(/var\(--([\w-]+)[^)]*\)/g)) {
        const name = match[1]
        if (!definitions.has(name) && !DYNAMIC_INLINE_CSS_VARS.has(name)) {
          undefinedUses.push({ name, file })
        }
      }
    })

    expect(undefinedUses).toEqual([])
  })

  it('forbids bare .btn elements without an explicit button variant in TSX components', () => {
    const offenders: string[] = []
    const bareBtn = /className=(?:"btn(?:\s+btn-(?:sm|lg|block|wide))*"|'btn(?:\s+btn-(?:sm|lg|block|wide))*')/
    for (const [file, source] of Object.entries(componentSources)) {
      const lines = source.split('\n')
      lines.forEach((line, idx) => {
        if (bareBtn.test(line)) offenders.push(`${file}:${idx + 1}: ${line.trim()}`)
      })
    }
    expect(offenders).toEqual([])
  })

  it('does not hard-code white text on accent-token backgrounds', () => {
    const findings = Object.entries(cssFiles).flatMap(([file, css]) =>
      hardcodedWhiteOnAccent(css, file),
    )

    expect(findings).toEqual([])
  })

  it('recognizes accent fallbacks when checking for hard-coded white text', () => {
    const sample = `
      .plain { background: var(--accent); color: white; }
      .fallback { background-color: var(--accent, #0ea5e9); color: #fff !important; }
      .allowed { background: var(--accent); color: var(--accent-contrast); }
    `

    expect(hardcodedWhiteOnAccent(sample, 'sample.css')).toEqual([
      { file: 'sample.css', selector: '.plain' },
      { file: 'sample.css', selector: '.fallback' },
    ])
  })

  it.each([
    [':root'],
    [":root[data-theme='light']"],
    [":root[data-theme='solarized-dark']"],
    [":root[data-theme='solarized-light']"],
    [":root[data-theme='monokai-dimmed']"],
  ])('%s keeps muted and accent text at normal-text contrast', (selector) => {
    const block = themeBlock(selector)
    const muted = token(block, 'text-muted')
    const primaryBackground = token(block, 'bg-primary')
    const secondaryBackground = token(block, 'bg-secondary')
    const accent = token(block, 'accent')
    const accentContrast = token(block, 'accent-contrast')

    expect(contrast(muted, primaryBackground)).toBeGreaterThanOrEqual(4.5)
    expect(contrast(muted, secondaryBackground)).toBeGreaterThanOrEqual(4.5)
    expect(contrast(accent, secondaryBackground)).toBeGreaterThanOrEqual(4.5)
    expect(contrast(accentContrast, accent)).toBeGreaterThanOrEqual(4.5)
  })

  it.each([':root', ":root[data-theme='light']", ":root[data-theme='solarized-dark']", ":root[data-theme='solarized-light']", ":root[data-theme='monokai-dimmed']"])('%s keeps semantic status text readable on tinted cards', selector => {
    const block = themeBlock(selector)
    const card = rgbaToken(block, 'bg-card')
    const base = composite(card.color, rgb(token(block, 'bg-primary')), card.alpha)
    for (const status of ['warning', 'danger', 'success', 'info']) {
      const fill = rgbaToken(block, `${status}-bg`)
      expect(rgbContrast(rgb(token(block, `${status}-text`)), composite(fill.color, base, fill.alpha)), status).toBeGreaterThanOrEqual(4.5)
    }
  })

  // The status fills are tuned for dots, bars and badges; as text the
  // Solarized accents fall to ~2.6–3:1. Text uses the per-theme *-text tokens.
  it('never colours text with a bare status fill token', () => {
    const offenders = Object.entries(cssFiles).flatMap(([file, css]) =>
      [...css.matchAll(/(?:^|[;{\s])color:\s*var\(--(warning|danger|success|info)[,)]/gm)].map(match => `${file}: --${match[1]}`),
    )
    expect(offenders).toEqual([])
  })

  // Toasts, popovers and dialogs sit on --bg-elevated; every text tone must stay AA there.
  it.each([':root', ":root[data-theme='light']", ":root[data-theme='solarized-dark']", ":root[data-theme='solarized-light']", ":root[data-theme='monokai-dimmed']"])('%s keeps text readable on the elevated surface', selector => {
    const block = themeBlock(selector)
    // The default theme's elevated surface is translucent: composite it over the page.
    const translucent = /--bg-elevated:\s*rgba\(/.test(block)
    const elevated = translucent
      ? (({ color, alpha }) => composite(color, rgb(token(block, 'bg-primary')), alpha))(rgbaToken(block, 'bg-elevated'))
      : rgb(token(block, 'bg-elevated'))
    // --accent-text is an alias of --accent in most themes.
    const textToken = (name: string) => block.match(new RegExp(`--${name}:\\s*var\\(--([\\w-]+)\\)`))?.[1] || name
    for (const name of ['text-primary', 'text-muted', 'accent-text', 'warning-text', 'danger-text', 'success-text', 'info-text']) {
      expect(rgbContrast(rgb(token(block, textToken(name))), elevated), name).toBeGreaterThanOrEqual(4.5)
    }
  })

  it.each([':root', ":root[data-theme='light']", ":root[data-theme='solarized-dark']", ":root[data-theme='solarized-light']", ":root[data-theme='monokai-dimmed']"])('%s keeps text on a solid warning fill readable', selector => {
    const block = themeBlock(selector)
    expect(contrast(token(block, 'warning-fill-text'), token(block, 'warning'))).toBeGreaterThanOrEqual(4.5)
  })

  it('uses the accessible secondary text token for infrastructure readiness summaries', () => {
    const rule = pagesCss.match(/\.monitor-infrastructure-summary\s*\{([\s\S]*?)\}/)?.[1] || ''
    expect(rule).toContain('color: var(--text-secondary)')
  })

  it.each([
    [':root'],
    [":root[data-theme='light']"],
    [":root[data-theme='solarized-dark']"],
    [":root[data-theme='solarized-light']"],
    [":root[data-theme='monokai-dimmed']"],
  ])('%s keeps infrastructure summaries legible over their composited row background', (selector) => {
    const block = themeBlock(selector)
    const primaryBackground = rgb(token(block, 'bg-primary'))
    const card = rgbaToken(block, 'bg-card')
    const row = rgbaToken(block, 'subtle-fill')
    const cardBackground = composite(card.color, primaryBackground, card.alpha)
    const rowBackground = composite(row.color, cardBackground, row.alpha)
    const summaryText = rgb(token(block, 'text-secondary'))

    expect(rgbContrast(summaryText, rowBackground)).toBeGreaterThanOrEqual(4.5)
  })

  // Error and blocked-status text once hard-coded the dark theme's red-300
  // (#fca5a5), which reads ~1.9:1 on the default light theme. It must come
  // from the per-theme --danger-text token and stay legible on cards.
  it('renders error text from the danger-text token, never a fixed dark-theme red', () => {
    const offenders = Object.entries(cssFiles)
      .filter(([name]) => !/json-viewer|snapshotbodypreview/i.test(name))
      .flatMap(([name, source]) => [...source.matchAll(/^\s*color:\s*#fca5a5\s*;/gim)].map(() => name))
    expect(offenders).toEqual([])
    for (const rule of ['.settings-error-inline', '.settings-errors p', '.authoring-correlation-error', '.authoring-session-status.blocked']) {
      const start = pagesCss.indexOf(`${rule} {`)
      expect(start, rule).toBeGreaterThanOrEqual(0)
      expect(pagesCss.slice(start, pagesCss.indexOf('}', start)), rule).toContain('color: var(--danger-text)')
    }
  })

  it.each([
    [':root'],
    [":root[data-theme='light']"],
    [":root[data-theme='solarized-dark']"],
    [":root[data-theme='solarized-light']"],
    [":root[data-theme='monokai-dimmed']"],
  ])('%s danger-text meets AA on the composited card background', (selector) => {
    const block = themeBlock(selector)
    const card = rgbaToken(block, 'bg-card')
    const cardBackground = composite(card.color, rgb(token(block, 'bg-primary')), card.alpha)
    expect(rgbContrast(rgb(token(block, 'danger-text')), cardBackground)).toBeGreaterThanOrEqual(4.5)
  })

  it.each([
    [':root'],
    [":root[data-theme='light']"],
    [":root[data-theme='solarized-dark']"],
    [":root[data-theme='solarized-light']"],
    [":root[data-theme='monokai-dimmed']"],
  ])('%s defines eight distinct chart slots that are visible on cards', (selector) => {
    const block = themeBlock(selector)
    const card = rgbaToken(block, 'bg-card')
    const cardBackground = composite(card.color, rgb(token(block, 'bg-primary')), card.alpha)
    const slots = Array.from({ length: 8 }, (_, index) => token(block, `chart-${index + 1}`).toLowerCase())
    expect(new Set(slots).size).toBe(slots.length)
    for (const slot of slots.slice(6)) {
      expect(rgbContrast(rgb(slot), cardBackground), slot).toBeGreaterThanOrEqual(3)
    }
  })

  it.each([
    [':root'],
    [":root[data-theme='light']"],
    [":root[data-theme='solarized-dark']"],
    [":root[data-theme='solarized-light']"],
    [":root[data-theme='monokai-dimmed']"],
  ])('%s keeps accent text and filled danger buttons at AA contrast', (selector) => {
    const block = themeBlock(selector)
    const card = rgbaToken(block, 'bg-card')
    const cardBackground = composite(card.color, rgb(token(block, 'bg-primary')), card.alpha)
    const accentText = block.match(/--accent-text:\s*(#[0-9a-fA-F]{6}|var\(--accent\))/)?.[1]
    expect(accentText).toBeDefined()
    const accentHex = accentText === 'var(--accent)' ? token(block, 'accent') : accentText!
    expect(rgbContrast(rgb(accentHex), cardBackground)).toBeGreaterThanOrEqual(4.5)
    const accentSoft = rgbaToken(block, 'accent-soft')
    const softOnCard = composite(accentSoft.color, cardBackground, accentSoft.alpha)
    expect(rgbContrast(rgb(accentHex), softOnCard)).toBeGreaterThanOrEqual(4.5)
    expect(contrast(token(block, 'code-text'), token(block, 'code-bg'))).toBeGreaterThanOrEqual(4.5)
    expect(contrast(token(block, 'danger-fill-text'), token(block, 'danger-fill'))).toBeGreaterThanOrEqual(4.5)
    expect(contrast(token(block, 'accent-contrast'), token(block, 'accent'))).toBeGreaterThanOrEqual(4.5)
    const successRgbMatch = block.match(/--success-rgb:\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/)
    expect(successRgbMatch).toBeTruthy()
    const successBg = composite(
      [Number(successRgbMatch![1]), Number(successRgbMatch![2]), Number(successRgbMatch![3])],
      rgb(token(block, 'bg-primary')),
      0.18,
    )
    expect(rgbContrast(rgb(token(block, 'success-text')), successBg)).toBeGreaterThanOrEqual(4.5)
  })

  it('never colors text with the raw accent token in stylesheets', () => {
    const offenders = Object.entries(cssFiles).filter(([, css]) => /(?<![-\w])color:\s*var\(--accent\)\s*[;}!]/.test(css)).map(([file]) => file)
    expect(offenders).toEqual([])
  })

  it('styles every filled danger button from the contrast-checked danger-fill tokens', () => {
    const offenders = Object.entries(cssFiles).flatMap(([file, css]) => Array.from(css.matchAll(/\.btn-danger(?::hover)?\s*\{([^}]*)\}/g))
      .filter(match => /background:\s*var\(--danger\)|color:\s*(?:white|#fff\b|var\(--accent-contrast\))/.test(match[1]))
      .map(() => file))
    expect(offenders).toEqual([])
  })

  it('replaces hardcoded cyan accents and white-on-danger declarations with theme tokens', () => {
    const hardcodedCyan = Object.entries(cssFiles)
      .filter(([, css]) => /rgba\(\s*0\s*,\s*163\s*,\s*255/.test(css))
      .map(([file]) => file)
    expect(hardcodedCyan).toEqual([])

    const whiteOnDanger = Object.entries(cssFiles).flatMap(([file, css]) =>
      Array.from(css.matchAll(/([^{}]+)\{([^{}]*)\}/g))
        .filter(([, , body]) => /background(?:-color)?\s*:\s*var\(--danger\b/.test(body) && /color\s*:\s*(?:white|#fff(?:fff)?)/i.test(body))
        .map(() => file),
    )
    expect(whiteOnDanger).toEqual([])
  })

  it('uses danger-text tokens instead of hardcoded status hex literals in RunReportPage.css', () => {
    const runReportCss = cssFiles['components/RunReportPage.css']
    expect(runReportCss).toBeTruthy()
    expect(runReportCss).not.toMatch(/#(?:d92d20|e5534b|f0b429)\b/i)
  })

  it('keeps canonical network phase tokens aligned across Waterfall, TimeAnatomy, live charts, and report models without --chart-4 red', () => {
    const waterfallCss = cssFiles['components/waterfall/Waterfall.css']
    const timeAnatomyCss = cssFiles['components/runReport/TimeAnatomy.css']
    expect(waterfallCss).toBeTruthy()
    expect(timeAnatomyCss).toBeTruthy()

    const cssToken = (css: string, name: string) =>
      new RegExp(`--${name}:\\s*([^;]+);`).exec(css)?.[1].trim() ?? ''

    const expectedSlots = {
      dns: 'var(--chart-6)',
      connect: 'var(--chart-3)',
      tls: 'var(--chart-1)',
      wait: 'var(--chart-5)',
      receive: 'var(--chart-2)',
      total: 'var(--text-muted)',
    }

    for (const [phase, slot] of Object.entries(expectedSlots)) {
      const bareSlot = slot.slice(4, -1) // e.g. --chart-6
      expect(cssToken(timeAnatomyCss, `phase-${phase}`)).toBe(slot)
      expect(cssToken(waterfallCss, `phase-${phase}`)).toContain(bareSlot)
      expect(cssToken(waterfallCss, `phase-${phase}`)).not.toContain('--chart-4')
    }

    expect(ANATOMY_SEGMENT_COLORS.dns).toBe(expectedSlots.dns)
    expect(ANATOMY_SEGMENT_COLORS.connect).toBe(expectedSlots.connect)
    expect(ANATOMY_SEGMENT_COLORS.tls).toBe(expectedSlots.tls)
    expect(ANATOMY_SEGMENT_COLORS.server).toBe(expectedSlots.wait)
    expect(ANATOMY_SEGMENT_COLORS.download).toBe(expectedSlots.receive)
    expect(ANATOMY_SEGMENT_COLORS.unsplit).toBe(expectedSlots.total)

    expect(PHASE_COMPONENTS.map(item => [item.key, item.color])).toEqual([
      ['dns', expectedSlots.dns],
      ['connect', expectedSlots.connect],
      ['tls', expectedSlots.tls],
      ['server', expectedSlots.wait],
      ['download', expectedSlots.receive],
    ])
    expect(NO_RESPONSE_COMPONENT.color).toBe(expectedSlots.total)

    expect(PHASE_SHARE_ROWS.map(row => [row.key, row.color])).toEqual([
      ['dns', `var(--phase-dns, ${expectedSlots.dns})`],
      ['connect', `var(--phase-connect, ${expectedSlots.connect})`],
      ['tls', `var(--phase-tls, ${expectedSlots.tls})`],
      ['server', `var(--phase-wait, ${expectedSlots.wait})`],
      ['download', `var(--phase-receive, ${expectedSlots.receive})`],
      ['noResponse', `var(--phase-total, ${expectedSlots.total})`],
    ])

    const txPhaseKeys = chartConfigs.find(chart => chart.id === 'tx_network_phases')?.keys ?? []
    expect(txPhaseKeys.map(item => [item.k, item.c])).toEqual([
      ['txDnsMs', expectedSlots.dns],
      ['txConnectMs', expectedSlots.connect],
      ['txTlsMs', expectedSlots.tls],
      ['txServerMs', expectedSlots.wait],
      ['txDownloadMs', expectedSlots.receive],
      ['txNoResponseMs', expectedSlots.total],
    ])

    expect(routeLatencyPhaseRows.map(row => [row.metric, row.color])).toEqual([
      ['total', expectedSlots.total],
      ['dns', expectedSlots.dns],
      ['connect', expectedSlots.connect],
      ['tls', expectedSlots.tls],
      ['ttfb', expectedSlots.wait],
    ])
  })
})
