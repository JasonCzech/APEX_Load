import { describe, expect, it } from 'vitest'

describe('app shell layout', () => {
  it('keeps page feedback in flow and the topbar full width across app pages', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const appCss = readFileSync(`${cwd}/src/App.css`, 'utf8') as string

    expect(cssRule(appCss, '.main-topbar')).toContain('margin: -20px -36px 24px;')
    // The sticky offset must cancel .main-content's top padding or a strip of
    // scrolling content shows above the bar.
    expect(cssRule(appCss, '.main-topbar')).toContain('top: -20px;')
    expect(cssRule(appCss, '.main-topbar')).toContain('padding: 10px 36px;')
    expect(cssRule(appCss, '.main-topbar-feedback')).toContain('position: relative;')
    expect(cssRule(appCss, '.main-topbar-feedback')).toContain('margin: 0 0 20px;')
    expect(cssRule(appCss, '.main-topbar-feedback')).toContain('padding: 8px 0;')
    expect(cssRule(appCss, '.main-topbar-feedback')).toContain('position: relative;')
    expect(cssRule(appCss, '.main-topbar-feedback')).not.toContain('position: sticky;')
    expect(cssRule(appCss, '.main-topbar-feedback')).not.toContain('top: 57px;')
    expect(appCss).not.toContain(':has(.command-center-page) > .main-topbar')
    expect(appCss).not.toContain('margin: -20px 0 24px;')
    expect(appCss).not.toContain('padding: 10px 0;')
  })

  it('adds extra topbar spacing on primary navigation pages', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const appCss = readFileSync(`${cwd}/src/App.css`, 'utf8') as string

    expect(cssRule(appCss, '.main-content.page-dashboard > .main-topbar,\n.main-content.page-new-test > .main-topbar,\n.main-content.page-command-center > .main-topbar,\n.main-content.page-monitoring > .main-topbar,\n.main-content.page-fleet > .main-topbar,\n.main-content.page-docs > .main-topbar,\n.main-content.page-access > .main-topbar,\n.main-content.page-settings > .main-topbar')).toContain('margin-bottom: 30px;')
  })
})

describe('printing', () => {
  // File > Print… prints the page showing, in any theme: it uses the light
  // theme's colors (chart series included), and the report composer hides the
  // page behind it only while it is open.
  it('prints in the light palette and leaves pages alone outside the composer', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const read = (path: string) => readFileSync(`${cwd}/${path}`, 'utf8') as string
    const appCss = read('src/App.css')
    const composerCss = read('src/components/ReportComposer.css')

    const light = cssTokens(cssRule(read('src/index.css'), ":root[data-theme='light']"))
    const printed = cssTokens(cssRule(appCss.slice(appCss.indexOf('@media print {')), ':root[data-theme]'))
    const colors = ['--text-primary', '--text-secondary', '--text-muted', '--danger-text', '--warning-text', '--success-text']
    for (const name of [...colors, ...[1, 2, 3, 4, 5, 6, 7, 8].map(slot => `--chart-${slot}`)]) {
      expect(printed[name], name).toBe(light[name])
    }

    const composerPrint = composerCss.slice(composerCss.indexOf('@media print {'))
    expect(composerPrint).not.toMatch(/^\s*body \* \{/m)
    expect(composerPrint).toContain('body:has(> .report-composer-overlay) > :not(.report-composer-overlay) {')
  })
})

describe('workspace companion rail and data table layout', () => {
  it('uses range media queries, zoom-compensated max-height, and no sticky checkbox overlaps', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const read = (path: string) => readFileSync(`${cwd}/${path}`, 'utf8') as string

    const railCss = read('src/components/ux/WorkspaceCompanionRail.css')
    expect(railCss).toContain('@media (width > 1320px)')
    expect(railCss).toContain('@media (width <= 1320px)')
    expect(railCss).not.toMatch(/@media\s*\([^)]*1321px\)/)
    expect(railCss).not.toContain('aspect-ratio')
    expect(railCss).toContain('100dvh / var(--dashboard-zoom, 1) - 92px')

    const tableCss = read('src/components/ux/WorkspaceDataTable.css')
    expect(cssRule(tableCss, '.workspace-table-wrap')).toContain('height: auto;')
    expect(cssRule(tableCss, '.workspace-table-wrap')).toContain('100dvh / var(--dashboard-zoom, 1) - 220px')
    expect(cssRule(tableCss, '.workspace-data-table th,\n.workspace-data-table td')).toContain('white-space: nowrap;')
    expect(cssRule(tableCss, '.workspace-data-table tbody td')).toContain('height: 38px;')
    expect(cssRule(tableCss, '.workspace-data-table thead th:has(.ux-info-popover-panel:not([hidden])),\n.workspace-data-table td.workspace-col-actions:has(.ux-row-actions[data-open])')).toContain('z-index: 31;')
    expect(cssRule(tableCss, '.workspace-data-table th.workspace-col-actions,\n.workspace-data-table td.workspace-col-actions')).toContain('-1px 0 0 var(--border)')
    expect(cssRule(tableCss, '.workspace-data-table .ux-row-actions-toggle,\n.workspace-data-table .workspace-inline-actions .btn-sm,\n.workspace-data-table .repository-row-actions .btn-sm')).toContain('min-height: 26px;')

    const rightRailCss = read('src/components/SettingsRightRail.css')
    expect(cssRule(rightRailCss, '.settings-companion-card-heading')).not.toContain('flex: 1 1 160px;')
    expect(cssRule(rightRailCss, '.settings-companion-card-header > .settings-companion-card-heading')).toContain('flex: 1 1 160px;')

    expect(read('src/components/ResultsPage.tsx')).toContain("import './ux/WorkspaceDataTable.css'")
    expect(read('src/components/ApplicationRepositoryPage.tsx')).toContain("import './ux/WorkspaceDataTable.css'")
    expect(read('src/components/ActivityPage.tsx')).toContain("import './ux/WorkspaceDataTable.css'")
    expect(read('src/components/ResultHeadline.css')).not.toContain('tbody tr.is-inspected td:last-child')

    const uxCss = read('src/components/ux/ux.css')
    expect(uxCss).not.toContain('td[aria-label="Repository asset"] { position: sticky; left: 0')
    expect(uxCss).not.toContain('.scripts-library-table tr > :nth-last-child(7)')
  })
})

describe('standalone layout fixes', () => {
  it('enforces zoom-compensated heights, fractional range media queries, and script editor container rules', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const read = (path: string) => readFileSync(`${cwd}/${path}`, 'utf8') as string
    const settingsRailCss = read('src/components/SettingsRightRail.css')
    expect(settingsRailCss).toContain('@media (width > 1320px)')
    expect(settingsRailCss).toContain('@media (width > 1100px) and (width <= 1320px)')
    expect(settingsRailCss).toContain('@media (width <= 1100px)')
    expect(settingsRailCss).not.toMatch(/@media\s*\([^)]*(?:1101px|1321px)\)/)
    expect(settingsRailCss).not.toContain('aspect-ratio')
    const settingsOver1320 = atRuleBlocks(settingsRailCss, '@media (width > 1320px)')
    for (const selector of [
      'body :is(.settings-tabbed-layout.has-settings-right-rail, .help-columns.has-help-right-rail) > .settings-right-rail',
      'body :is(.settings-tabbed-layout.has-settings-right-rail, .help-columns.has-help-right-rail) > .settings-right-rail-restore',
    ]) {
      const rule = cssRule(settingsOver1320, selector)
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100vh / var(--dashboard-zoom, 1) - 92px))')
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100dvh / var(--dashboard-zoom, 1) - 92px))')
    }

    const sectionNavCss = read('src/sectionNavigation.css')
    expect(sectionNavCss).toContain('@media (width > 1100px)')
    expect(sectionNavCss).toContain('@media (width <= 1100px)')
    expect(sectionNavCss).not.toMatch(/@media\s*\((?:min-width:\s*1101px|max-width:\s*1100px)\)/)

    const pagesCss = read('src/components/Pages.css')
    expect(cssRule(pagesCss, '.dashboard-workspace-card-library')).toContain('100vh / var(--dashboard-zoom, 1) - 96px')
    expect(cssRule(pagesCss, '.dashboard-workspace-card-library')).toContain('100dvh / var(--dashboard-zoom, 1) - 96px')
    expect(cssRule(pagesCss, '.run-calendar-detail')).toContain('100vh / var(--dashboard-zoom, 1) - 156px')
    expect(cssRule(pagesCss, '.run-calendar-detail')).toContain('100dvh / var(--dashboard-zoom, 1) - 156px')
    expect(atRuleBlocks(pagesCss, '@media (width <= 900px)')).toContain('.run-calendar-workspace.detail-collapsed')
    const pagesOver900 = atRuleBlocks(pagesCss, '@media (width > 900px)')
    expect(pagesOver900).toContain('.run-calendar-workspace.detail-collapsed')
    expect(pagesOver900).toContain('.run-calendar-detail-panel .ux-panel-toggle.ux-panel-rail')
    expect(pagesOver900).toContain('flex-direction: column;')
    expect(pagesOver900).toContain('writing-mode: vertical-rl;')
    expect(atRuleBlocks(pagesCss, '@media (width > 768px)')).toContain('.topbar-page-section-toggle')
    expect(atRuleBlocks(pagesCss, '@media (width <= 768px)')).toContain('.topbar-title-mode')
    expect(pagesCss).not.toMatch(/@media\s*\([^)]*(?:min-width:\s*901px|min-width:\s*769px)\)/)
    expect(pagesCss).not.toContain('aspect-ratio')

    const dashboardCss = read('src/components/DashboardPage.css')
    expect(dashboardCss).not.toContain('grid-template-columns: minmax(0, 1fr) 54px')
    expect(cssRule(dashboardCss, '.release-panel-card')).toContain('100vh / var(--dashboard-zoom, 1) - 112px')
    expect(cssRule(dashboardCss, '.release-panel-card')).toContain('100dvh / var(--dashboard-zoom, 1) - 112px')
    expect(dashboardCss).toContain('@media (width <= 980px)')
    expect(dashboardCss).toContain('@media (width > 980px) and (width <= 1380px)')
    expect(dashboardCss).toContain('@media (width > 980px)')
    expect(dashboardCss).not.toMatch(/@media\s*\([^)]*(?:min-width:\s*981px|max-width:\s*980px)\)/)
    expect(dashboardCss).not.toContain('aspect-ratio')

    const monitoringCss = read('src/components/MonitoringRightRail.css')
    expect(monitoringCss).toContain('@media (width > 1320px)')
    expect(monitoringCss).toContain('@media (width <= 1320px)')
    expect(monitoringCss).not.toMatch(/@media\s*\([^)]*1321px\)/)
    expect(monitoringCss).not.toContain('aspect-ratio')
    const monitoringOver1320 = atRuleBlocks(monitoringCss, '@media (width > 1320px)')
    for (const selector of [
      'body .monitoring-tabbed-layout.has-monitoring-right-rail > .settings-right-rail',
      'body .monitoring-tabbed-layout.has-monitoring-right-rail > .settings-right-rail-restore',
    ]) {
      const rule = cssRule(monitoringOver1320, selector)
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100vh / var(--dashboard-zoom, 1) - 92px))')
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100dvh / var(--dashboard-zoom, 1) - 92px))')
    }

    const recordingCss = read('src/components/RecordingStudio.css')
    expect(recordingCss).toContain('@media (width > 1320px)')
    expect(recordingCss).toContain('@media (width <= 1320px)')
    expect(recordingCss).not.toMatch(/@media\s*\([^)]*1321px\)/)
    expect(recordingCss).not.toContain('aspect-ratio')
    const recordingOver1320 = atRuleBlocks(recordingCss, '@media (width > 1320px)')
    for (const selector of [
      'body .recording-studio-layout.has-recording-right-rail > .settings-right-rail',
      'body .recording-studio-layout.has-recording-right-rail > .settings-right-rail-restore',
    ]) {
      const rule = cssRule(recordingOver1320, selector)
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100vh / var(--dashboard-zoom, 1) - 92px))')
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100dvh / var(--dashboard-zoom, 1) - 92px))')
    }

    const importRailCss = read('src/components/ImportRightRail.css')
    expect(importRailCss).toContain('@media (width > 1199px)')
    expect(importRailCss).toContain('@media (width <= 1199px)')
    expect(importRailCss).not.toMatch(/@media\s*\([^)]*(?:min-width:\s*1200px|max-width:\s*1199px)\)/)
    expect(importRailCss).not.toContain('aspect-ratio')
    const importOver1199 = atRuleBlocks(importRailCss, '@media (width > 1199px)')
    for (const selector of [
      '.scripts-import-layout > .import-right-rail',
      '.scripts-import-layout > .import-right-rail-restore',
    ]) {
      const rule = cssRule(importOver1199, selector)
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100vh / var(--dashboard-zoom, 1) - 92px))')
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100dvh / var(--dashboard-zoom, 1) - 92px))')
    }

    const testHubCss = read('src/components/TestHub.css')
    expect(testHubCss).toContain('@media (width > 1120px)')
    expect(testHubCss).toContain('@media (width <= 1120px)')
    expect(testHubCss).not.toMatch(/@media\s*\([^)]*1121px\)/)
    expect(testHubCss).not.toContain('aspect-ratio')
    const testHubOver1120 = atRuleBlocks(testHubCss, '@media (width > 1120px)')
    for (const selector of [
      'body .scenario-builder-workspace.has-scenario-right-rail > .scenario-right-rail',
      'body .scenario-builder-workspace.has-scenario-right-rail > .settings-right-rail-restore',
    ]) {
      const rule = cssRule(testHubOver1120, selector)
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100vh / var(--dashboard-zoom, 1) - 92px))')
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100dvh / var(--dashboard-zoom, 1) - 92px))')
    }

    const scriptEditorCss = read('src/components/ScriptEditor.css')
    expect(scriptEditorCss).not.toMatch(/@media\s*\((?:min-width:\s*901px|max-width:\s*900px|min-width:\s*961px|max-width:\s*960px)\)/)
    expect(scriptEditorCss).not.toContain('aspect-ratio')
    expect(cssRule(scriptEditorCss, '.debugger-shell.debug-dock-collapsed')).toContain('--debugger-dock-offset: 42px;')
    expect(cssRule(scriptEditorCss, '.author-code-center')).toContain('max-height: none;')
    expect(cssRule(scriptEditorCss, '.author-code-center')).not.toContain('calc(100vh - 255px)')
    expect(cssRule(scriptEditorCss, '.editor-utility-sidebar')).toContain('max-height: none;')
    expect(cssRule(scriptEditorCss, '.editor-utility-sidebar')).not.toContain('calc(100vh - 255px)')
    const seUnder960 = atRuleBlocks(scriptEditorCss, '@media (width <= 960px)')
    expect(seUnder960).toContain('.debugger-shell')
    expect(seUnder960).toContain('minmax(max(420px, 52vh), 1fr) 220px max-content 260px')
    expect(seUnder960).toContain('minmax(max(420px, 52vh), 1fr) 220px max-content minmax(42px, auto)')
    expect(seUnder960).toContain('minmax(max(420px, 52vh), 1fr) 220px 320px minmax(42px, auto)')
    expect(seUnder960).not.toContain('38px;')
    expect(seUnder960).toContain('.debugger-center.collapsed')
    const seOver960 = atRuleBlocks(scriptEditorCss, '@media (width > 960px)')
    expect(seOver960).toContain('.editor-body.workspace-debug .debugger-shell.debug-dock-collapsed { grid-template-rows: minmax(160px, 1fr) minmax(42px, auto); }')
    expect(seOver960).not.toContain('38px;')
    expect(seOver960).toContain('.debugger-shell.browser-evidence-workspace.debugger-detail-collapsed')
    expect(seOver960).not.toContain('grid-template-rows: minmax(0, 1fr) 42px;')
    const seOver960WideContainer = atRuleBlocks(seOver960, '@container script-editor (width > 1100px)')
    expect(seOver960WideContainer).toContain('.debugger-center .debugger-detail-restore.ux-panel-toggle.ux-panel-rail')
    expect(seOver960WideContainer).toContain('flex-direction: column;')
    expect(seOver960WideContainer).toContain('writing-mode: vertical-rl;')
    expect(atRuleBlocks(scriptEditorCss, '@media (width <= 900px)')).not.toContain('.editor-utility-sidebar')
    expect(atRuleBlocks(scriptEditorCss, '@media (width <= 900px)')).not.toContain('.actions-sidebar')
    expect(atRuleBlocks(scriptEditorCss, '@media (width <= 900px)')).not.toContain('.author-code-center')
    expect(atRuleBlocks(scriptEditorCss, '@media (width <= 900px)')).not.toContain('max-height: 56vh;')
    const seWideOutline = atRuleBlocks(scriptEditorCss, '@container script-editor (width > 1100px)', true)
    expect(seWideOutline).toContain('.actions-sidebar-restore.ux-panel-toggle.ux-panel-rail')
    expect(seWideOutline).toContain('writing-mode: vertical-rl;')
    expect(seWideOutline).not.toContain('.debugger-detail-restore')
    const seNarrowOutline = atRuleBlocks(scriptEditorCss, '@container script-editor (max-width: 1100px)')
    expect(seNarrowOutline).toContain('.actions-content-grid > .actions-sidebar { width: 100%; border-right: none; border-bottom: 1px solid var(--border); }')
    expect(seNarrowOutline).toContain('.actions-sidebar-restore.ux-panel-toggle.ux-panel-rail')
    expect(seNarrowOutline).toContain('.editor-body.workspace-debug .debugger-shell > .debugger-center.collapsed')
    expect(seNarrowOutline).toContain('.debugger-center .debugger-detail-restore.ux-panel-toggle.ux-panel-rail')
    expect(seNarrowOutline).toContain('writing-mode: horizontal-tb;')
    expect(atRuleBlocks(scriptEditorCss, '@container script-editor (width > 700px)')).toContain('.utility-sidebar-restore.ux-panel-toggle.ux-panel-rail')
    expect(atRuleBlocks(scriptEditorCss, '@container script-editor (max-width: 700px)')).toContain('.utility-sidebar-restore.ux-panel-toggle.ux-panel-rail')
    const seUnder700 = atRuleBlocks(scriptEditorCss, '@container (max-width: 700px)')
    expect(seUnder700).toContain('.actions-content-grid > .actions-sidebar.collapsed { flex: 0 0 auto; min-height: 0; }')
    expect(seUnder700).toContain('.actions-content-grid > .editor-utility-sidebar.collapsed { flex: 0 0 auto; min-height: 0;')
    expect(seUnder700).not.toContain('max-height: 320px;')
    const seUnder1100 = atRuleBlocks(scriptEditorCss, '@container (max-width: 1100px)')
    expect(seUnder1100).toContain('.editor-body.workspace-debug .debugger-shell.debug-dock-collapsed > .debugger-bottom { height: auto; min-height: 42px; }')
    expect(seUnder1100).not.toContain('height: 38px;')
    const debugShell1100Idx = scriptEditorCss.indexOf('.editor-body.workspace-debug .debugger-shell > .debugger-bottom { height: min(var(--bottom-h, 220px), 50vh); }')
    expect(debugShell1100Idx).toBeGreaterThan(-1)
    const lastUnder700Idx = scriptEditorCss.lastIndexOf('@container (max-width: 700px)')
    expect(lastUnder700Idx).toBeGreaterThan(debugShell1100Idx)
    const afterLastUnder700 = scriptEditorCss.slice(lastUnder700Idx)
    const trailingUnder700 = atRuleBlocks(afterLastUnder700, '@container (max-width: 700px)')
    expect(trailingUnder700).toContain('.editor-body.workspace-debug .debugger-shell > .debugger-rail, .editor-body.workspace-debug .debugger-shell > .debugger-code-center, .editor-body.workspace-debug .debugger-shell > .debugger-center { min-height: 360px; height: 60vh; flex: 0 0 auto; width: 100%; }')
    expect(trailingUnder700).toContain('.editor-body.workspace-debug .debugger-shell > .debugger-bottom { flex: 0 0 auto; height: 260px; min-height: 0; }')
    expect(afterLastUnder700).not.toContain('height: min(var(--bottom-h, 220px), 50vh);')

    const uxCss = read('src/components/ux/ux.css')
    const uxNarrow = atRuleBlocks(uxCss, '@media (max-width: 980px)')
    expect(uxNarrow).not.toContain('.actions-sidebar-restore')
    expect(uxNarrow).not.toContain('.utility-sidebar-restore')
    expect(uxNarrow).toContain('.ux-panel-toggle.ux-panel-rail')
    expect(uxCss).not.toContain('aspect-ratio')
  })
})

function atRuleBlocks(css: string, header: string, topLevelOnly = false): string {
  const escaped = header.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const regex = new RegExp(topLevelOnly ? `(?:^|\\n)(${escaped}\\s*\\{)` : `${escaped}\\s*\\{`, 'g')
  const blocks: string[] = []
  let match: RegExpExecArray | null
  while ((match = regex.exec(css)) !== null) {
    const start = topLevelOnly ? match.index + (match[0].length - match[1].length) : match.index
    let depth = 0
    let end = match.index + match[0].length - 1
    for (let i = end; i < css.length; i++) {
      if (css[i] === '{') depth++
      else if (css[i] === '}') {
        depth--
        if (depth === 0) {
          end = i + 1
          break
        }
      }
    }
    blocks.push(css.slice(start, end))
  }
  expect(blocks.length, header).toBeGreaterThan(0)
  return blocks.join('\n')
}

function cssTokens(rule: string): Record<string, string> {
  return Object.fromEntries(Array.from(rule.matchAll(/(--[a-z0-9-]+):\s*([^;]+);/g), match => [match[1], match[2].trim()]))
}

function cssRule(css: string, selector: string) {
  const start = css.indexOf(`${selector} {`)
  expect(start).toBeGreaterThanOrEqual(0)
  const end = css.indexOf('}', start)
  expect(end).toBeGreaterThan(start)
  return css.slice(start, end + 1)
}
