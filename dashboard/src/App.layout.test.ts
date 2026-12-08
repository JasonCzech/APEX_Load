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

  it('keeps uniform topbar bottom spacing across app pages', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const appCss = readFileSync(`${cwd}/src/App.css`, 'utf8') as string

    expect(cssRule(appCss, '.main-topbar')).toContain('margin: -20px -36px 24px;')
    expect(appCss).not.toContain('margin-bottom: 30px;')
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
    expect(composerPrint).toContain('body:has(> .report-composer-dialog-layer) > :not(.report-composer-dialog-layer) {')
    expect(composerPrint).toContain('.ux-dialog-layer.report-composer-dialog-layer {')
    expect(composerPrint).toContain('.ux-dialog-layer.report-composer-dialog-layer .report-composer-overlay,')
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
    expect(cssRule(tableCss, '.workspace-data-table thead th:has(.ux-info-popover-panel:not([hidden])),\n.workspace-data-table td.workspace-col-actions:has(.ux-row-actions[data-open])')).toContain('z-index: 4;')
    expect(cssRule(tableCss, '.workspace-data-table th.workspace-col-actions,\n.workspace-data-table td.workspace-col-actions')).toContain('-1px 0 0 var(--border)')
    expect(cssRule(tableCss, '.workspace-data-table .ux-row-actions-toggle,\n.workspace-data-table .workspace-inline-actions .btn-sm,\n.workspace-data-table .repository-row-actions .btn-sm')).toContain('min-height: 26px;')

    const rightRailCss = read('src/components/SettingsRightRail.css')
    expect(cssRule(rightRailCss, '.settings-companion-card-heading')).not.toContain('flex: 1 1 160px;')
    expect(cssRule(rightRailCss, '.settings-companion-card-header > .settings-companion-card-heading')).toContain('flex: 1 1 160px;')
    const settingsHelpOver1320 = atRuleBlocks(rightRailCss, '@media (width > 1320px)')
    expect(cssRule(settingsHelpOver1320, 'body .help-columns.has-help-right-rail:not(.right-rail-collapsed)')).toContain('grid-template-columns: 264px minmax(0, 1fr) 320px;')

    const scriptEditorTsx = read('src/components/ScriptEditor.tsx')
    const scriptDebuggerTsx = read('src/components/ScriptReplayDebuggerView.tsx')
    expect(scriptEditorTsx).toContain("import { EditorPaneResizer } from './EditorWorkbenchRail'")
    expect(scriptEditorTsx).toContain('<EditorPaneResizer')
    expect(scriptDebuggerTsx).toContain("import { EditorPaneResizer } from './EditorWorkbenchRail'")
    expect(scriptDebuggerTsx).toContain('<EditorPaneResizer')
    expect(read('src/components/ScriptCreateOptions.tsx')).toContain('right-rail-collapsed')
    const testHubTsx = read('src/components/TestHub.tsx')
    expect(testHubTsx).not.toContain('<div className="workspace-companion-layout">')
    expect(testHubTsx).toContain('plansRailState.collapsed ? \' right-rail-collapsed\' : \'\'')
    expect(read('src/components/RunReportPage.css')).not.toMatch(/\.run-report-areas\s*\{[^}]*position:\s*sticky/)
    const editorCss = read('src/components/ScriptEditor.css')
    expect(editorCss).toContain('.debugger-shell.browser-evidence-workspace.debugger-detail-collapsed:not(.debugger-rail-collapsed)')
    expect(editorCss).toContain('.debugger-shell.browser-evidence-workspace.debugger-rail-collapsed.debugger-detail-collapsed')
    expect(atRuleBlocks(editorCss, '@container script-editor (width <= 960px)')).toContain('.debugger-shell.debugger-rail-collapsed')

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
    // New run's right rail scrolls once zoom shortens it; its cards must keep their height, or the
    // Run timing card (overflow hidden, so no content minimum) collapses and clips its launch buttons.
    expect(cssRule(pagesCss, '.new-test-sidebar-column')).toContain('100dvh / var(--dashboard-zoom, 1) - 92px')
    expect(cssRule(pagesCss, '.new-test-sidebar-column')).toContain('overflow-y: auto;')
    expect(cssRule(pagesCss, '.new-test-sidebar-column > *')).toContain('flex-shrink: 0;')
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
    const dashboardPageSource = read('src/components/DashboardPage.tsx')
    const dashboardRailSource = read('src/components/DashboardRightRail.tsx')
    expect(dashboardPageSource).toContain('<DashboardRightRail')
    expect(dashboardPageSource).toContain('workspace-companion-layout')
    expect(dashboardRailSource).toContain('<WorkspaceCompanionRail')
    expect(dashboardCss).not.toContain('grid-template-columns: minmax(0, 1fr) 54px')
    expect(cssRule(dashboardCss, '.load-comparison-select select')).toContain('min-height: 34px;')
    expect(cssRule(dashboardCss, '.load-comparison-select select')).toContain('white-space: nowrap;')
    expect(dashboardCss).toContain('@media (max-width: 780px)')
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
    expect(importRailCss).toContain('@media (width > 1320px)')
    expect(importRailCss).toContain('@media (width <= 1320px)')
    expect(importRailCss).not.toMatch(/@media\s*\([^)]*(?:min-width:\s*1200px|max-width:\s*1199px|1321px)\)/)
    expect(importRailCss).not.toContain('aspect-ratio')
    const importOver1320 = atRuleBlocks(importRailCss, '@media (width > 1320px)')
    for (const selector of [
      '.scripts-import-layout > .import-right-rail',
      '.scripts-import-layout > .import-right-rail-restore',
    ]) {
      const rule = cssRule(importOver1320, selector)
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100vh / var(--dashboard-zoom, 1) - 92px))')
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100dvh / var(--dashboard-zoom, 1) - 92px))')
    }

    const testHubCss = read('src/components/TestHub.css')
    expect(testHubCss).toContain('@media (width > 1320px)')
    expect(testHubCss).toContain('@media (width <= 1320px)')
    expect(testHubCss).not.toMatch(/@media\s*\([^)]*1321px\)/)
    expect(testHubCss).not.toContain('aspect-ratio')
    const testHubOver1320 = atRuleBlocks(testHubCss, '@media (width > 1320px)')
    for (const selector of [
      'body .scenario-builder-workspace.has-scenario-right-rail > .scenario-right-rail',
      'body .scenario-builder-workspace.has-scenario-right-rail > .settings-right-rail-restore',
    ]) {
      const rule = cssRule(testHubOver1320, selector)
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100vh / var(--dashboard-zoom, 1) - 92px))')
      expect(rule).toContain('var(--settings-right-rail-max-height, calc(100dvh / var(--dashboard-zoom, 1) - 92px))')
    }

    const scriptEditorCss = read('src/components/ScriptEditor.css')
    expect(scriptEditorCss).not.toMatch(/@media\s*\((?:min-width:\s*901px|max-width:\s*900px|min-width:\s*961px|max-width:\s*960px|width\s*<=\s*960px|width\s*>\s*960px)\)/)
    expect(scriptEditorCss).not.toContain('aspect-ratio')
    expect(cssRule(scriptEditorCss, '.debugger-shell.debug-dock-collapsed')).toContain('--debugger-dock-offset: 42px;')
    expect(cssRule(scriptEditorCss, '.author-code-center')).toContain('max-height: none;')
    expect(cssRule(scriptEditorCss, '.author-code-center')).not.toContain('calc(100vh - 255px)')
    expect(cssRule(scriptEditorCss, '.editor-utility-sidebar')).toContain('max-height: none;')
    expect(cssRule(scriptEditorCss, '.editor-utility-sidebar')).not.toContain('calc(100vh - 255px)')
    const seUnder960 = atRuleBlocks(scriptEditorCss, '@container script-editor (width <= 960px)')
    expect(seUnder960).toContain('.debugger-shell')
    expect(seUnder960).toContain('minmax(max(420px, 52vh / var(--dashboard-zoom, 1)), 1fr) 220px max-content 260px')
    expect(seUnder960).toContain('minmax(max(420px, 52vh / var(--dashboard-zoom, 1)), 1fr) 220px max-content minmax(42px, auto)')
    expect(seUnder960).toContain('minmax(max(420px, 52vh / var(--dashboard-zoom, 1)), 1fr) 220px 320px minmax(42px, auto)')
    expect(seUnder960).not.toContain('38px;')
    expect(seUnder960).toContain('.debugger-center.collapsed')
    const seOver960 = atRuleBlocks(scriptEditorCss, '@container script-editor (width > 960px)')
    expect(seOver960).toContain('.editor-body.workspace-debug .debugger-shell { grid-template-rows: minmax(220px, 1fr) minmax(100px, min(var(--bottom-h, 220px), 50vh / var(--dashboard-zoom, 1))); }')
    expect(seOver960).toContain('.editor-body.workspace-debug .debugger-shell.debug-dock-collapsed { grid-template-rows: minmax(160px, 1fr) minmax(42px, auto); }')
    expect(seOver960).not.toContain('38px;')
    expect(seOver960).toContain('.debugger-shell.browser-evidence-workspace.debugger-detail-collapsed')
    expect(seOver960).not.toContain('grid-template-rows: minmax(0, 1fr) 42px;')
    expect(atRuleBlocks(scriptEditorCss, '@media (width <= 900px)')).not.toContain('.editor-utility-sidebar')
    expect(atRuleBlocks(scriptEditorCss, '@media (width <= 900px)')).not.toContain('.actions-sidebar')
    expect(atRuleBlocks(scriptEditorCss, '@media (width <= 900px)')).not.toContain('.author-code-center')
    expect(atRuleBlocks(scriptEditorCss, '@media (width <= 900px)')).not.toContain('max-height: 56vh;')
    const seWideOutline = atRuleBlocks(scriptEditorCss, '@container script-editor (width > 1100px)', true)
    expect(seWideOutline).toContain('.actions-sidebar-restore.ux-panel-toggle.ux-panel-rail')
    expect(seWideOutline).toContain('writing-mode: vertical-rl;')
    expect(seWideOutline).toContain('.debugger-detail-restore.ux-panel-toggle.ux-panel-rail')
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
    expect(cssRule(scriptEditorCss, '.debugger-shell')).toContain('--debugger-dock-offset: min(var(--bottom-h, 220px), 50vh / var(--dashboard-zoom, 1));')
    expect(cssRule(scriptEditorCss, '.debug-run-history[open], .debug-breakpoint-controls[open]')).toContain('max-height: calc(45vh / var(--dashboard-zoom, 1));')
    const debugSavedRunsCss = read('src/components/DebugSavedRuns.css')
    expect(cssRule(debugSavedRunsCss, '.debug-saved-runs-table-wrap')).toContain('max-block-size: min(560px, 65vh / var(--dashboard-zoom, 1));')
    expect(cssRule(scriptEditorCss, '.modal.author-insert-dialog')).toContain('calc((100vw - 32px) * var(--dashboard-zoom-inverse, 1))')
    expect(cssRule(scriptEditorCss, '.modal.author-insert-dialog')).toContain('calc((100dvh - 48px) * var(--dashboard-zoom-inverse, 1))')
    expect(cssRule(scriptEditorCss, '.author-body-document .cm-scroller')).toContain('max-height: calc(60vh / var(--dashboard-zoom, 1));')
    const debugShell1100Idx = scriptEditorCss.indexOf('.editor-body.workspace-debug .debugger-shell > .debugger-bottom { height: min(var(--bottom-h, 220px), 50vh / var(--dashboard-zoom, 1)); }')
    expect(debugShell1100Idx).toBeGreaterThan(-1)
    const lastUnder700Idx = scriptEditorCss.lastIndexOf('@container (max-width: 700px)')
    expect(lastUnder700Idx).toBeGreaterThan(debugShell1100Idx)
    const afterLastUnder700 = scriptEditorCss.slice(lastUnder700Idx)
    const trailingUnder700 = atRuleBlocks(afterLastUnder700, '@container (max-width: 700px)')
    expect(trailingUnder700).toContain('.editor-body.workspace-debug .debugger-shell > .debugger-rail, .editor-body.workspace-debug .debugger-shell > .debugger-code-center, .editor-body.workspace-debug .debugger-shell > .debugger-center { min-height: 360px; height: calc(60vh / var(--dashboard-zoom, 1)); flex: 0 0 auto; width: 100%; }')
    expect(trailingUnder700).toContain('.editor-body.workspace-debug .debugger-shell > .debugger-bottom { flex: 0 0 auto; height: 260px; min-height: 0; }')
    expect(afterLastUnder700).not.toContain('height: min(var(--bottom-h, 220px), 50vh / var(--dashboard-zoom, 1));')
    const under900DialogIdx = scriptEditorCss.indexOf('.editor-dialog-backdrop > .editor-dialog,')
    expect(under900DialogIdx).toBeGreaterThan(-1)
    for (const [selector, maxPx] of [
      ['.editor-dialog.parameter-choice-dialog', '620px'],
      ['.editor-dialog.parameter-occurrence-dialog', '780px'],
      ['.editor-dialog.replay-screenshot-dialog', '1100px'],
      ['.editor-dialog.save-block-dialog', '440px'],
      ['.imported-parameter-mappings-dialog', '920px'],
      ['.editor-dialog.server-parameterization-dialog', '960px'],
      ['.metadata-json-dialog', '1100px'],
      ['.editor-dialog.add-parameter-dialog', '680px'],
    ] as const) {
      const ruleIdx = scriptEditorCss.indexOf(`${selector} {`)
      expect(ruleIdx, selector).toBeGreaterThan(-1)
      expect(ruleIdx, `${selector} should precede @media (width <= 900px)`).toBeLessThan(under900DialogIdx)
      const widthBase = selector === '.editor-dialog.add-parameter-dialog' ? '100vw - 32px' : '100vw - 48px'
      expect(cssRule(scriptEditorCss, selector)).toContain(`min(${maxPx}, calc((${widthBase}) * var(--dashboard-zoom-inverse, 1)))`)
    }
    expect(cssRule(scriptEditorCss, '.ux-dialog-layer .ux-modal-dialog.move-dataset-pool-dialog')).toContain('--ux-modal-width: 560px;')
    expect(cssRule(scriptEditorCss, '.move-dataset-pool-dialog .ux-modal-body')).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(cssRule(scriptEditorCss, '.editor-dialog.add-parameter-dialog')).toContain('min(calc(86dvh * var(--dashboard-zoom-inverse, 1)), calc((100dvh - 40px) * var(--dashboard-zoom-inverse, 1)), 820px)')
    expect(cssRule(scriptEditorCss, '.add-parameter-dialog-body')).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(cssRule(scriptEditorCss, '.add-parameter-dialog-body')).toContain('overflow-x: hidden;')
    expect(cssRule(scriptEditorCss, '.add-parameter-section')).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(cssRule(scriptEditorCss, '.add-parameter-section')).toContain('min-width: 0;')
    expect(cssRule(scriptEditorCss, '.add-parameter-import-box')).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(cssRule(scriptEditorCss, '.add-parameter-import-box')).toContain('min-width: 0;')
    expect(cssRule(scriptEditorCss, '.add-parameter-file-label input[type="file"]')).toContain('box-sizing: border-box;')
    expect(cssRule(scriptEditorCss, '.add-parameter-file-label input[type="file"]')).toContain('max-width: 100%;')
    const addParamGridRule = cssRule(scriptEditorCss, '.add-parameter-dialog .add-parameter-section .parameter-settings-grid')
    expect(addParamGridRule).toContain('minmax(min(180px, 100%), 1fr)')
    expect(addParamGridRule).toContain('padding: 0;')
    const paramSettingsSelectIdx = scriptEditorCss.lastIndexOf('.parameter-settings-grid select {')
    expect(paramSettingsSelectIdx).toBeGreaterThan(-1)
    const paramSettingsSelectRule = scriptEditorCss.slice(paramSettingsSelectIdx, scriptEditorCss.indexOf('}', paramSettingsSelectIdx) + 1)
    expect(paramSettingsSelectRule).toContain('overflow: hidden;')
    expect(paramSettingsSelectRule).toContain('text-overflow: ellipsis;')
    const authorSelectIdx = scriptEditorCss.lastIndexOf('.author-insert-dialog select, .author-body-toolbar select {')
    expect(authorSelectIdx).toBeGreaterThan(-1)
    const authorSelectRule = scriptEditorCss.slice(authorSelectIdx, scriptEditorCss.indexOf('}', authorSelectIdx) + 1)
    expect(authorSelectRule).toContain('overflow: hidden;')
    expect(authorSelectRule).toContain('text-overflow: ellipsis;')
    expect(cssRule(scriptEditorCss, '.txn-name-dialog')).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(cssRule(scriptEditorCss, '.txn-name-dialog')).toContain('overflow-wrap: anywhere;')
    const authorInsertRule = cssRule(scriptEditorCss, '.modal.author-insert-dialog')
    expect(authorInsertRule).toContain('box-sizing: border-box;')
    expect(authorInsertRule).toContain('overflow-x: hidden;')
    expect(authorInsertRule).toContain('overflow-y: auto;')
    expect(authorInsertRule).toContain('overflow-wrap: anywhere;')
    const authorInsertGroupRule = cssRule(scriptEditorCss, '.author-insert-group')
    expect(authorInsertGroupRule).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(authorInsertGroupRule).toContain('min-width: 0;')
    expect(authorInsertGroupRule).toContain('max-width: 100%;')
    const datasetReadPanelRule = cssRule(scriptEditorCss, '.ux-info-popover-panel.dataset-read-popover-panel')
    expect(datasetReadPanelRule).toContain('calc((100vw - 24px) * var(--dashboard-zoom-inverse, 1))')
    expect(datasetReadPanelRule).toContain('min-width: min(220px, calc((100vw - 24px) * var(--dashboard-zoom-inverse, 1)));')
    expect(datasetReadPanelRule).toContain('overflow-x: hidden;')
    expect(datasetReadPanelRule).toContain('overflow-wrap: anywhere;')
    expect(datasetReadPanelRule).toContain('min(calc(70dvh * var(--dashboard-zoom-inverse, 1)), calc((100dvh - 32px) * var(--dashboard-zoom-inverse, 1)))')
    expect(cssRule(scriptEditorCss, '.dataset-read-popover-panel .dataset-read-explainer')).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(cssRule(scriptEditorCss, '.dataset-read-popover-panel .dataset-read-explainer')).toContain('min-width: 0;')
    expect(cssRule(scriptEditorCss, '.dataset-read-popover-panel .dataset-usage')).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(cssRule(scriptEditorCss, '.dataset-read-popover-panel .dataset-usage')).toContain('min-width: 0;')
    expect(cssRule(scriptEditorCss, '.dataset-read-channel')).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(cssRule(scriptEditorCss, '.dataset-read-channel')).toContain('overflow-wrap: anywhere;')
    expect(cssRule(scriptEditorCss, '.dataset-read-links > button')).toContain('display: inline-block;')
    expect(cssRule(scriptEditorCss, '.dataset-read-links > button')).toContain('max-width: 100%;')
    expect(cssRule(scriptEditorCss, '.dataset-read-links > button')).toContain('white-space: normal;')
    expect(cssRule(scriptEditorCss, '.dataset-read-links > button')).toContain('overflow-wrap: anywhere;')
    expect(cssRule(scriptEditorCss, '.editor-dialog.server-parameterization-dialog')).toContain('min(calc(82dvh * var(--dashboard-zoom-inverse, 1)), calc((100dvh - 48px) * var(--dashboard-zoom-inverse, 1)))')
    expect(cssRule(scriptEditorCss, '.metadata-json-dialog')).toContain('min(calc(80dvh * var(--dashboard-zoom-inverse, 1)), calc((100dvh - 48px) * var(--dashboard-zoom-inverse, 1)))')
    expect(cssRule(scriptEditorCss, '.replay-screenshot-dialog-image')).toContain('calc(100vh / var(--dashboard-zoom, 1) - 180px)')
    const paramPanelRule = cssRule(scriptEditorCss, '.parameter-info-panel')
    expect(paramPanelRule).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(paramPanelRule).toContain('box-sizing: border-box;')
    expect(paramPanelRule).toContain('min-width: 0;')
    expect(paramPanelRule).toContain('max-width: 100%;')
    const paramGroupRule = cssRule(scriptEditorCss, '.parameter-info-group')
    expect(paramGroupRule).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(paramGroupRule).toContain('min-width: 0;')
    expect(paramGroupRule).toContain('max-width: 100%;')
    const paramReadonlyRule = cssRule(scriptEditorCss, '.parameter-type-readonly')
    expect(paramReadonlyRule).toContain('box-sizing: border-box;')
    expect(paramReadonlyRule).toContain('flex-wrap: wrap;')
    expect(paramReadonlyRule).toContain('min-width: 0;')
    expect(paramReadonlyRule).toContain('max-width: 100%;')
    expect(cssRule(scriptEditorCss, '.parameter-type-readonly strong')).toContain('overflow-wrap: anywhere;')
    const paramReadonlyMonoRule = cssRule(scriptEditorCss, '.parameter-type-readonly .cell-mono')
    expect(paramReadonlyMonoRule).toContain('white-space: normal;')
    expect(paramReadonlyMonoRule).toContain('overflow-wrap: anywhere;')
    expect(paramReadonlyMonoRule).not.toContain('white-space: nowrap;')
    expect(cssRule(scriptEditorCss, '.editor-dialog-header')).toContain('flex-shrink: 0;')
    expect(cssRule(scriptEditorCss, '.editor-dialog-header')).toContain('min-width: 0;')
    const dialogWrapperRule = cssRule(scriptEditorCss, '.editor-dialog > :is(form, div):has(> .editor-dialog-body)')
    expect(dialogWrapperRule).toContain('display: flex;')
    expect(dialogWrapperRule).toContain('flex-direction: column;')
    expect(dialogWrapperRule).toContain('flex: 1 1 auto;')
    expect(dialogWrapperRule).toContain('min-height: 0;')
    expect(dialogWrapperRule).toContain('overflow-x: hidden;')
    expect(dialogWrapperRule).toContain('overflow-y: auto;')
    const dialogBodyRule = cssRule(scriptEditorCss, '\n.editor-dialog-body')
    expect(dialogBodyRule).toContain('flex: 1 1 auto;')
    expect(dialogBodyRule).toContain('min-height: 0;')
    expect(dialogBodyRule).toContain('overflow: auto;')
    const dialogFooterRule = cssRule(scriptEditorCss, '.editor-dialog-footer')
    expect(dialogFooterRule).toContain('display: flex;')
    expect(dialogFooterRule).toContain('flex-shrink: 0;')
    expect(dialogFooterRule).toContain('flex-wrap: wrap;')
    const actionMenuRule = cssRule(scriptEditorCss, '.action-parameter-menu')
    expect(actionMenuRule).toContain('z-index: var(--z-popover, 120);')
    expect(actionMenuRule).toContain('width: max-content;')
    expect(actionMenuRule).toContain('calc((100vw - 16px) * var(--dashboard-zoom-inverse, 1))')
    expect(actionMenuRule).toContain('calc((100dvh - 16px) * var(--dashboard-zoom-inverse, 1))')
    expect(actionMenuRule).toContain('overflow-y: auto;')
    const actionMenuTitleRule = cssRule(scriptEditorCss, '.action-parameter-menu .panel-title')
    expect(actionMenuTitleRule).toContain('min-width: 0;')
    expect(actionMenuTitleRule).toContain('max-width: 100%;')
    expect(actionMenuTitleRule).toContain('white-space: normal;')
    expect(actionMenuTitleRule).toContain('overflow-wrap: anywhere;')
    expect(cssRule(scriptEditorCss, '.editor-dialog-header > *')).toContain('min-width: 0;')
    expect(cssRule(scriptEditorCss, '.editor-dialog-header > *')).toContain('max-width: 100%;')
    expect(cssRule(scriptEditorCss, '.editor-dialog-header :is(h1, h2, h3, h4, p, .editor-dialog-subtitle)')).toContain('overflow-wrap: anywhere;')
    expect(cssRule(scriptEditorCss, '.editor-dialog-header > button')).toContain('flex-shrink: 0;')
    const headerMonoRule = cssRule(scriptEditorCss, '.editor-dialog-header :is(.cell-mono, code)')
    expect(headerMonoRule).toContain('overflow-wrap: anywhere;')
    expect(headerMonoRule).toContain('white-space: normal;')
    expect(cssRule(scriptEditorCss, '.editor-dialog-subtitle')).toContain('min-width: 0;')
    expect(cssRule(scriptEditorCss, '.editor-dialog-subtitle')).toContain('overflow-wrap: anywhere;')
    const scopeNoteRule = cssRule(scriptEditorCss, '.parameter-scope-note')
    expect(scopeNoteRule).toContain('box-sizing: border-box;')
    expect(scopeNoteRule).toContain('min-width: 0;')
    expect(scopeNoteRule).toContain('max-width: 100%;')
    expect(scopeNoteRule).toContain('overflow-wrap: anywhere;')
    expect(cssRule(scriptEditorCss, '.parameter-scope-note code')).toContain('overflow-wrap: anywhere;')
    const renameControlRule = cssRule(scriptEditorCss, '.parameter-rename-control')
    expect(renameControlRule).toContain('min-width: 0;')
    expect(renameControlRule).toContain('max-width: 100%;')
    expect(cssRule(scriptEditorCss, '.parameter-rename-control p')).toContain('overflow-wrap: anywhere;')
    expect(cssRule(scriptEditorCss, '.parameter-rename-control code')).toContain('overflow-wrap: anywhere;')
    const seUnder900 = atRuleBlocks(scriptEditorCss, '@media (width <= 900px)')
    expect(seUnder900).toContain('.editor-dialog-backdrop,')
    expect(seUnder900).toContain('.ux-dialog-layer .editor-dialog-backdrop { padding: calc(12px * var(--dashboard-zoom-inverse, 1)); }')
    expect(seUnder900).toContain('.editor-dialog-backdrop > .editor-dialog,')
    expect(seUnder900).toContain('.ux-dialog-layer .editor-dialog {')
    expect(seUnder900).toContain('width: calc((100vw - 24px) * var(--dashboard-zoom-inverse, 1));')
    expect(seUnder900).toContain('max-width: calc((100vw - 24px) * var(--dashboard-zoom-inverse, 1));')
    expect(seUnder900).toContain('max-height: calc((100dvh - 24px) * var(--dashboard-zoom-inverse, 1));')
    const dialogBodyChildRule = cssRule(scriptEditorCss, '.editor-dialog:not(.parameter-data-document) .editor-dialog-body > :is(p, ul, ol, label),\n.move-dataset-pool-dialog .ux-modal-body > :is(p, ul, ol, label)')
    expect(dialogBodyChildRule).toContain('min-width: 0;')
    expect(dialogBodyChildRule).toContain('max-width: 100%;')
    expect(dialogBodyChildRule).toContain('overflow-wrap: anywhere;')
    expect(cssRule(scriptEditorCss, '.editor-dialog:not(.parameter-data-document) .editor-dialog-body :is(code, .cell-mono),\n.move-dataset-pool-dialog .ux-modal-body :is(code, .cell-mono)')).toContain('overflow-wrap: anywhere;')
    const dialogInputRule = cssRule(scriptEditorCss, '.editor-dialog:not(.parameter-data-document) .editor-dialog-body :is(input:not([type="checkbox"]):not([type="radio"]), select, textarea)')
    expect(dialogInputRule).toContain('box-sizing: border-box;')
    expect(dialogInputRule).toContain('min-width: 0;')
    expect(dialogInputRule).toContain('max-width: 100%;')
    expect(cssRule(scriptEditorCss, '.move-dataset-pool-dialog :is(.editor-dialog-body, .ux-modal-body) > label')).toContain('grid-template-columns: minmax(0, 1fr);')
    const moveDatasetInputRule = cssRule(scriptEditorCss, '.move-dataset-pool-dialog :is(.editor-dialog-body, .ux-modal-body) :is(input, select, textarea)')
    expect(moveDatasetInputRule).toContain('box-sizing: border-box;')
    expect(moveDatasetInputRule).toContain('width: 100%;')
    expect(moveDatasetInputRule).toContain('min-width: 0;')
    expect(moveDatasetInputRule).toContain('max-width: 100%;')
    const seCompactViewport = atRuleBlocks(scriptEditorCss, '@media (width <= 900px), (height <= 560px)')
    expect(seCompactViewport).toContain('.editor-dialog:not(.parameter-data-document),')
    expect(seCompactViewport).toContain('overflow-x: hidden;')
    expect(seCompactViewport).toContain('overflow-y: auto;')
    expect(seCompactViewport).toContain('flex: 0 0 auto;')
    expect(seCompactViewport).toContain('max-height: none;')
    expect(seCompactViewport).toContain('overflow: visible;')
    expect(seCompactViewport).toContain('.editor-dialog:not(.parameter-data-document) .editor-dialog-header')
    expect(seCompactViewport).toContain('.editor-dialog:not(.parameter-data-document) .editor-dialog-body')
    expect(seCompactViewport).toContain('.editor-dialog:not(.parameter-data-document) :is(.editor-dialog-footer, .add-parameter-dialog-footer)')

    const actionChecksCss = read('src/components/ActionChecks.css')
    expect(actionChecksCss).not.toContain('aspect-ratio')
    expect(cssRule(actionChecksCss, '.modal.correlation-review-dialog')).toContain('calc((100vw - 32px) * var(--dashboard-zoom-inverse, 1))')
    expect(cssRule(actionChecksCss, '.modal.correlation-review-dialog')).toContain('calc((100dvh - 48px) * var(--dashboard-zoom-inverse, 1))')
    const corrTitleRule = cssRule(actionChecksCss, '.correlation-review-dialog > h3')
    expect(corrTitleRule).toContain('min-width: 0;')
    expect(corrTitleRule).toContain('overflow-wrap: anywhere;')
    const corrLabelRule = cssRule(actionChecksCss, '.correlation-review-dialog > label')
    expect(corrLabelRule).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(corrLabelRule).toContain('min-width: 0;')
    expect(corrLabelRule).toContain('max-width: min(320px, 100%);')
    const corrInputRule = cssRule(actionChecksCss, '.correlation-review-dialog > label input')
    expect(corrInputRule).toContain('box-sizing: border-box;')
    expect(corrInputRule).toContain('width: 100%;')
    expect(corrInputRule).toContain('min-width: 0;')
    expect(corrInputRule).toContain('max-width: 100%;')
    expect(cssRule(actionChecksCss, '.correlation-review-extractor-spec')).toContain('grid-template-columns: minmax(0, min(140px, 40%)) minmax(0, 1fr);')
    const corrUsesRule = cssRule(actionChecksCss, '.correlation-review-uses')
    expect(corrUsesRule).toContain('box-sizing: border-box;')
    expect(corrUsesRule).toContain('max-width: 100%;')
    const corrUsesLegendRule = cssRule(actionChecksCss, '.correlation-review-uses > legend')
    expect(corrUsesLegendRule).toContain('box-sizing: border-box;')
    expect(corrUsesLegendRule).toContain('max-width: 100%;')
    expect(corrUsesLegendRule).toContain('white-space: normal;')
    expect(corrUsesLegendRule).toContain('overflow-wrap: anywhere;')
    expect(cssRule(actionChecksCss, '.correlation-review-uses > legend code')).toContain('overflow-wrap: anywhere;')
    expect(atRuleBlocks(actionChecksCss, '@media (width <= 520px)')).toContain('.correlation-review-extractor-spec { grid-template-columns: minmax(0, 1fr); gap: 4px; }')

    const parameterFormCss = read('src/components/ParameterForm.css')
    expect(parameterFormCss).not.toContain('aspect-ratio')
    expect(cssRule(parameterFormCss, '.parameter-form')).toContain('min-width: 0;')
    expect(cssRule(parameterFormCss, '.parameter-form')).toContain('max-width: 100%;')
    const paramFormGridRule = cssRule(parameterFormCss, '.parameter-form-group .parameter-settings-grid')
    expect(paramFormGridRule).toContain('repeat(auto-fit, minmax(min(190px, 100%), 1fr))')
    expect(paramFormGridRule).toContain('box-sizing: border-box;')
    expect(paramFormGridRule).toContain('min-width: 0;')
    expect(paramFormGridRule).toContain('max-width: 100%;')
    expect(paramFormGridRule).toContain('padding: 0;')
    expect(cssRule(parameterFormCss, '.parameter-form-field')).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(cssRule(parameterFormCss, '.parameter-form-field')).toContain('min-width: 0;')
    expect(cssRule(parameterFormCss, '.parameter-form-field')).toContain('max-width: 100%;')
    expect(cssRule(parameterFormCss, '.parameter-form-field select')).toContain('overflow: hidden;')
    expect(cssRule(parameterFormCss, '.parameter-form-field select')).toContain('text-overflow: ellipsis;')
    const paramFieldChildRule = cssRule(parameterFormCss, '.parameter-form-field > *')
    expect(paramFieldChildRule).toContain('min-width: 0;')
    expect(paramFieldChildRule).toContain('max-width: 100%;')
    expect(paramFieldChildRule).toContain('overflow-wrap: anywhere;')
    expect(cssRule(parameterFormCss, '.parameter-form-field code')).toContain('overflow-wrap: anywhere;')
    expect(cssRule(parameterFormCss, '.parameter-form-field textarea')).toContain('box-sizing: border-box;')
    expect(cssRule(parameterFormCss, '.parameter-form-field textarea')).toContain('max-width: 100%;')
    const paramFormAdvancedRule = cssRule(parameterFormCss, '.parameter-form-advanced')
    expect(paramFormAdvancedRule).toContain('min-width: 0;')
    expect(paramFormAdvancedRule).toContain('max-width: 100%;')
    expect(cssRule(parameterFormCss, '.parameter-form-ignored li > span')).toContain('overflow-wrap: anywhere;')
    expect(cssRule(parameterFormCss, '.parameter-form-actions,\n.parameter-form-field > [role="alert"]')).toContain('overflow-wrap: anywhere;')
    expect(cssRule(parameterFormCss, '.parameter-form-inherited')).toContain('min-width: 0;')
    expect(cssRule(parameterFormCss, '.parameter-form-inherited')).toContain('max-width: 100%;')
    expect(cssRule(parameterFormCss, '.parameter-form-inherited')).toContain('overflow-wrap: anywhere;')

    const groupRunSettingsCss = read('src/components/GroupRunSettingsDialog.css')
    expect(groupRunSettingsCss).not.toContain('aspect-ratio')
    const groupDialogRule = cssRule(groupRunSettingsCss, '.editor-dialog.group-run-settings-dialog')
    expect(groupDialogRule).toContain('min(980px, calc((100vw - 48px) * var(--dashboard-zoom-inverse, 1)))')
    expect(groupDialogRule).toContain('calc((100vw - 48px) * var(--dashboard-zoom-inverse, 1))')
    expect(groupDialogRule).toContain('min(calc(88dvh * var(--dashboard-zoom-inverse, 1)), calc((100dvh - 48px) * var(--dashboard-zoom-inverse, 1)), 900px)')
    const groupMessagesChildRule = cssRule(groupRunSettingsCss, '.group-run-settings-messages > *')
    expect(groupMessagesChildRule).toContain('min-width: 0;')
    expect(groupMessagesChildRule).toContain('max-width: 100%;')
    expect(groupMessagesChildRule).toContain('overflow-wrap: anywhere;')
    const groupContextMenuRule = cssRule(groupRunSettingsCss, '.action-parameter-menu.command-group-context-menu')
    expect(groupContextMenuRule).toContain('z-index: var(--z-modal-nested, 240);')
    expect(groupContextMenuRule).toContain('zoom: var(--dashboard-zoom, 1);')
    const groupDialogUnder900 = atRuleBlocks(groupRunSettingsCss, '@media (width <= 900px)')
    expect(groupDialogUnder900).toContain('.editor-dialog.group-run-settings-dialog')
    expect(groupDialogUnder900).toContain('calc((100vw - 24px) * var(--dashboard-zoom-inverse, 1))')
    expect(groupDialogUnder900).toContain('calc((100dvh - 24px) * var(--dashboard-zoom-inverse, 1))')

    const inputsPanelCss = read('src/components/InputsPanel.css')
    expect(inputsPanelCss).not.toContain('aspect-ratio')
    const inputsOverrideRule = cssRule(inputsPanelCss, '.editor-dialog.group-run-settings-dialog.inputs-override-dialog')
    expect(inputsOverrideRule).toContain('min(720px, calc((100vw - 48px) * var(--dashboard-zoom-inverse, 1)))')
    expect(inputsOverrideRule).toContain('min(calc(88dvh * var(--dashboard-zoom-inverse, 1)), calc((100dvh - 48px) * var(--dashboard-zoom-inverse, 1)))')
    const inputsUnder900 = atRuleBlocks(inputsPanelCss, '@media (width <= 900px)')
    expect(inputsUnder900).toContain('.editor-dialog.group-run-settings-dialog.inputs-override-dialog')
    expect(inputsUnder900).toContain('calc((100vw - 24px) * var(--dashboard-zoom-inverse, 1))')
    expect(inputsUnder900).toContain('calc((100dvh - 24px) * var(--dashboard-zoom-inverse, 1))')

    const uxCss = read('src/components/ux/ux.css')
    const uxNarrow = atRuleBlocks(uxCss, '@media (max-width: 980px)')
    expect(uxNarrow).not.toContain('.actions-sidebar-restore')
    expect(uxNarrow).not.toContain('.utility-sidebar-restore')
    expect(uxNarrow).toContain('.ux-panel-toggle.ux-panel-rail')
    expect(uxCss).not.toContain('aspect-ratio')
    const layerBaseRule = cssRule(uxCss, '.ux-dialog-layer,\n.ux-popover-layer')
    expect(layerBaseRule).toContain('zoom: var(--dashboard-zoom, 1);')
    const popoverLayerIdx = uxCss.lastIndexOf('.ux-popover-layer {')
    expect(uxCss.slice(popoverLayerIdx, uxCss.indexOf('}', popoverLayerIdx) + 1)).toContain('z-index: var(--z-popover, 120);')
    expect(cssRule(uxCss, ':is(.ux-dialog-layer, [aria-modal="true"]) > :is(.ux-info-popover-panel, .ux-row-actions-menu)')).toContain('z-index: var(--z-modal-nested, 240);')
    expect(uxCss).toContain('.ux-slide-over-drawer')
    expect(cssRule(uxCss, '.ux-modal-form')).toContain('min-height: 0;')
    expect(cssRule(uxCss, ':where(.ux-dialog-layer) .ux-modal-dialog--lg')).toContain('--ux-modal-width: 760px;')
    const compactNumberRule = cssRule(
      uxCss,
      '.parameter-form-field input.compact-fit-number:not([type="checkbox"]):not([type="radio"]),\n.ux-dialog-layer input.compact-fit-number:not([type="checkbox"]):not([type="radio"]),\n.script-editor input.compact-fit-number:not([type="checkbox"]):not([type="radio"]),\n.action-editor-panel input.compact-fit-number:not([type="checkbox"]):not([type="radio"]),\n.parameter-value-preview-row input.compact-fit-number:not([type="checkbox"]):not([type="radio"])',
    )
    expect(compactNumberRule).toContain('width: 108px;')
    const rowActionsMenuRule = cssRule(uxCss, '.ux-row-actions-menu')
    expect(rowActionsMenuRule).toContain('z-index: var(--z-popover, 120);')
    expect(rowActionsMenuRule).toContain('box-sizing: border-box;')
    expect(rowActionsMenuRule).toContain('width: max-content;')
    expect(rowActionsMenuRule).toContain('min-width: min(180px, calc((100vw - 16px) * var(--dashboard-zoom-inverse, 1)));')
    expect(rowActionsMenuRule).toContain('calc((100vw - 16px) * var(--dashboard-zoom-inverse, 1))')
    expect(rowActionsMenuRule).toContain('max-height: calc((100dvh - 16px) * var(--dashboard-zoom-inverse, 1));')
    expect(rowActionsMenuRule).toContain('overflow-x: hidden;')
    expect(rowActionsMenuRule).toContain('overflow-y: auto;')
    expect(rowActionsMenuRule).toContain('overflow-wrap: anywhere;')
    expect(rowActionsMenuRule).toContain('white-space: normal;')
    const rowActionsBtnRule = cssRule(uxCss, '.ux-row-actions-menu > button')
    expect(rowActionsBtnRule).toContain('box-sizing: border-box;')
    expect(rowActionsBtnRule).toContain('min-width: 0;')
    expect(rowActionsBtnRule).toContain('white-space: normal;')
    expect(rowActionsBtnRule).toContain('overflow-wrap: anywhere;')
    const infoPopoverRule = cssRule(uxCss, '.ux-info-popover-panel')
    expect(infoPopoverRule).toContain('z-index: var(--z-popover, 120);')
    expect(infoPopoverRule).toContain('box-sizing: border-box;')
    expect(infoPopoverRule).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(infoPopoverRule).toContain('min-width: min(220px, calc((100vw - 16px) * var(--dashboard-zoom-inverse, 1)));')
    expect(infoPopoverRule).toContain('calc((100vw - 16px) * var(--dashboard-zoom-inverse, 1))')
    expect(infoPopoverRule).toContain('max-height: calc((100dvh - 16px) * var(--dashboard-zoom-inverse, 1));')
    expect(infoPopoverRule).toContain('overflow-x: hidden;')
    expect(infoPopoverRule).toContain('overflow-y: auto;')
    expect(infoPopoverRule).toContain('overflow-wrap: anywhere;')
    expect(cssRule(uxCss, '.ux-info-popover-panel > *')).toContain('min-width: 0;')
    expect(cssRule(uxCss, '.ux-info-list > div')).toContain('grid-template-columns: minmax(min(84px, 42%), min(120px, 42%)) minmax(0, 1fr);')
    expect(cssRule(uxCss, '.ux-info-list > div')).toContain('min-width: 0;')
    expect(cssRule(uxCss, '.ux-info-list dt')).toContain('min-width: 0;')
    expect(cssRule(uxCss, '.ux-info-list dd')).toContain('min-width: 0;')
    expect(cssRule(uxCss, '.ux-info-list dd .reference-key-badge')).toContain('flex-wrap: wrap;')
    expect(cssRule(uxCss, '.ux-info-list dd .reference-key-badge')).toContain('max-width: 100%;')
    expect(cssRule(uxCss, '.ux-row-actions-note')).toContain('min-width: 0;')
    expect(cssRule(uxCss, '.ux-row-actions-note')).toContain('overflow-wrap: anywhere;')
    expect(cssRule(uxCss, '.ux-context-menu')).toContain('box-sizing: border-box;')
    expect(cssRule(uxCss, '.ux-context-menu')).toContain('width: max-content;')
    expect(cssRule(uxCss, '.ux-context-menu')).toContain('min-width: min(200px, calc((100vw - 16px) * var(--dashboard-zoom-inverse, 1)));')
    expect(cssRule(uxCss, '.ux-context-menu')).toContain('calc((100vw - 16px) * var(--dashboard-zoom-inverse, 1))')
    expect(cssRule(uxCss, '.ux-context-menu')).toContain('max-height: calc((100dvh - 16px) * var(--dashboard-zoom-inverse, 1));')
    expect(cssRule(uxCss, '.ux-context-menu')).toContain('overflow-x: hidden;')
    expect(cssRule(uxCss, '.ux-context-menu')).toContain('overflow-y: auto;')
    expect(cssRule(uxCss, '.ux-context-menu-item')).toContain('box-sizing: border-box;')
    expect(cssRule(uxCss, '.ux-context-menu-item')).toContain('min-width: 0;')
    const contextTipRule = cssRule(uxCss, '.ux-tooltip.ux-context-menu-tip')
    expect(contextTipRule).toContain('z-index: 10001;')
    expect(contextTipRule).toContain('box-sizing: border-box;')
    expect(contextTipRule).toContain('width: max-content;')
    expect(contextTipRule).toContain('min(260px, calc((100vw - 16px) * var(--dashboard-zoom-inverse, 1)))')
    expect(contextTipRule).toContain('max-height: calc((100dvh - 16px) * var(--dashboard-zoom-inverse, 1));')
    expect(contextTipRule).toContain('overflow-y: auto;')
    expect(contextTipRule).toContain('overflow-wrap: anywhere;')
    const undoNoticeRule = cssRule(uxCss, '.ux-undo-notice')
    expect(undoNoticeRule).toContain('box-sizing: border-box;')
    expect(undoNoticeRule).toContain('width: max-content;')
    expect(undoNoticeRule).toContain('bottom: calc(24px * var(--dashboard-zoom-inverse, 1));')
    expect(undoNoticeRule).toContain('calc((100vw - 32px) * var(--dashboard-zoom-inverse, 1))')
    expect(undoNoticeRule).toContain('max-height: calc((100dvh - 48px) * var(--dashboard-zoom-inverse, 1));')
    expect(undoNoticeRule).toContain('overflow-x: hidden;')
    expect(undoNoticeRule).toContain('overflow-y: auto;')
    expect(undoNoticeRule).toContain('overflow-wrap: anywhere;')
    const undoSpanRule = cssRule(uxCss, '.ux-undo-notice > span')
    expect(undoSpanRule).toContain('min-width: 0;')
    expect(undoSpanRule).toContain('max-width: 100%;')
    expect(undoSpanRule).toContain('overflow-wrap: anywhere;')

    const linkDataPoolCss = read('src/components/LinkDataPoolDialog.css')
    expect(linkDataPoolCss).not.toContain('aspect-ratio')
    const linkBodyRule = cssRule(linkDataPoolCss, '.link-data-pool-dialog .editor-dialog-body')
    expect(linkBodyRule).toContain('grid-template-columns: minmax(0, 1fr);')
    expect(cssRule(linkDataPoolCss, '.link-data-pool-dialog .editor-dialog-body > *')).toContain('min-width: 0;')
    expect(cssRule(linkDataPoolCss, '.link-data-pool-dialog .editor-dialog-body > *')).toContain('overflow-wrap: anywhere;')
    expect(cssRule(linkDataPoolCss, '.link-data-pool-option > span')).toContain('min-width: 0;')
    expect(cssRule(linkDataPoolCss, '.link-data-pool-option > span')).toContain('overflow-wrap: anywhere;')

    const debugCompletionSummaryCss = read('src/components/DebugCompletionSummary.css')
    for (const [label, cssText] of [
      ['src/components/ScriptEditor.css', scriptEditorCss],
      ['src/components/DebugSavedRuns.css', debugSavedRunsCss],
      ['src/components/DebugCompletionSummary.css', debugCompletionSummaryCss],
      ['src/components/ActionChecks.css', actionChecksCss],
      ['src/components/ParameterForm.css', parameterFormCss],
      ['src/components/GroupRunSettingsDialog.css', groupRunSettingsCss],
      ['src/components/InputsPanel.css', inputsPanelCss],
      ['src/components/LinkDataPoolDialog.css', linkDataPoolCss],
      ['src/components/ux/ux.css', uxCss],
    ] as const) {
      const stripped = cssText.replace(/\/\*[\s\S]*?\*\//g, '')
      const uncompensated = stripped
        .split('\n')
        .map(line => line.trim())
        .filter(line => /\b\d+(?:\.\d+)?d?v[wh]\b/.test(line) && !line.includes('--dashboard-zoom'))
      expect(uncompensated, `${label} has uncompensated viewport units`).toEqual([])
    }
  })

  it('styles the sidebar New run primary action without an outline box', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const sidebarCss = readFileSync(`${cwd}/src/components/Sidebar.css`, 'utf8') as string
    const themeCss = readFileSync(`${cwd}/src/themeComponents.css`, 'utf8') as string

    expect(cssRule(sidebarCss, '.nav-item-primary')).not.toContain('box-shadow:')
    expect(cssRule(sidebarCss, '.nav-item-primary:hover')).not.toContain('box-shadow:')
    expect(cssRule(sidebarCss, '.nav-item-primary.active,\n.nav-item-primary.active:hover')).not.toContain('box-shadow:')
    expect(themeCss).not.toContain(':not(.nav-item-primary)')
    expect(cssRule(themeCss, ':root[data-theme] body .sidebar .nav-item.active')).toContain('box-shadow: inset 3px 0 0 var(--brand-highlight);')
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
