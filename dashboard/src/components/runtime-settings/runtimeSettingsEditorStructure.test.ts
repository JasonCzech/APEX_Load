import { describe, expect, it } from 'vitest'
import { RUNTIME_SETTINGS_SURFACE_MODES } from './canonicalRuntimeTaxonomy'
import authorViewSource from '../ScriptRuntimeSettingsView.tsx?raw'
import groupEditorSource from '../RuntimeSettingsGroupEditor.tsx?raw'
import debugPanelSource from '../DebugSessionOverridesPanel.tsx?raw'
import overrideFieldsSource from './ScenarioOverrideFields.tsx?raw'

// The canonical editor shell and its rail are a header the surfaces mount
// around their own field bodies; the Author view wraps itself in the shell.

const sharedSources = import.meta.glob<string>(['./*.{ts,tsx}', '!./*.test.{ts,tsx}'], { query: '?raw', import: 'default', eager: true })
const groupEditorTreeSources = import.meta.glob<string>(['../RuntimeSettingsGroupEditor.tsx', '../runtimeTabs/*.tsx', '!../runtimeTabs/*.test.tsx'], { query: '?raw', import: 'default', eager: true })
const authorSectionSources = import.meta.glob<string>(['../ScriptRuntimeSettings*Section*.tsx', '../KafkaRuntimeSection.tsx', '!../*.test.tsx'], { query: '?raw', import: 'default', eager: true })
const appSources = import.meta.glob<string>(['../../**/*.tsx', '!../../**/*.test.tsx', '!../../test/**'], { query: '?raw', import: 'default', eager: true })

async function readStylesheet(relativePath: string): Promise<string> {
  // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
  return readFileSync(`${cwd}/src/components/${relativePath}`, 'utf8') as string
}

describe('runtime settings editor structure', () => {
  it('keeps the shared runtime settings modules free of imports of the Author view', () => {
    const importers = Object.entries(sharedSources)
      .filter(([, source]) => /from\s+['"]\.\.\/ScriptRuntimeSettingsView['"]/.test(source))
      .map(([file]) => file)
    expect(importers).toEqual([])
  })

  it('has a production mount for every surface mode the shell and rail accept', () => {
    const mounted = new Set<string>()
    for (const source of Object.values(appSources)) {
      for (const match of source.matchAll(/<(?:RuntimeSettingsEditor|CanonicalRuntimeGroupRail)\b[^>]*?\bmode=(?:"(\w+)"|\{([^}]*)\})/g)) {
        if (match[1]) mounted.add(match[1])
        for (const literal of (match[2] ?? '').matchAll(/'(\w+)'/g)) mounted.add(literal[1])
      }
    }
    expect([...mounted].sort()).toEqual([...RUNTIME_SETTINGS_SURFACE_MODES].sort())
  })

  it('renders every Author section from a section component, none inline in the view', () => {
    // Each section lives in a file by canonical group (ScriptRuntimeSettings*Section(s).tsx).
    expect(authorViewSource).not.toMatch(/className=\{`settings-section/)
    for (const section of ['ScriptConfig', 'ThinkTime', 'Pacing', 'RunLogic', 'ErrorHandling', 'TransactionSla', 'HttpTransport', 'BrowserEmulation', 'JavaVuser', 'Logging']) {
      expect(authorViewSource).toContain(`<${section}RuntimeSection`)
    }
  })

  it('renders each canonical group panel of the scenario editor from its own tab component', () => {
    for (const component of ['TargetIdentityOverrideTab', 'ThinkTimeOverrideTab', 'PacingOverrideTab', 'RunLogicOverrideTab', 'ErrorsLoggingOverrideTab', 'TransactionSlaOverrideTab', 'HttpTransportOverrideTab', 'BrowserEmulationOverrideTab', 'SoapOverrideTab']) {
      expect(groupEditorSource).toContain(`<${component}`)
    }
  })

  it('uses vertical subcategory tabs (not a second top-level section tab list) in the Author view and keeps the scenario editor free of tab lists beside canonical groups', () => {
    expect(groupEditorSource).not.toMatch(/role="tab"/)
    expect(groupEditorSource).not.toMatch(/<TabList\b/)
    expect(authorViewSource).not.toMatch(/runtime-settings-tabs/)
    expect(authorViewSource).not.toMatch(/aria-label="Runtime setting categories"/)
    expect(authorViewSource).toMatch(/aria-orientation="vertical"/)
    expect(authorViewSource).toMatch(/className="runtime-subcategory-tablist"/)
  })

  it('imports the stylesheets that define the group editor layout, so every host renders it styled', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readdirSync, readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const dir = `${cwd}/src/components`
    const componentStylesheets = Object.fromEntries((readdirSync(dir) as string[])
      .filter(name => name.endsWith('.css'))
      .map(name => [`../${name}`, readFileSync(`${dir}/${name}`, 'utf8') as string]))
    const imported = new Set(Array.from(groupEditorSource.matchAll(/^import '\.\/([\w-]+\.css)'/gm), match => `../${match[1]}`))
    for (const className of ['scenario-browser-grid', 'scenario-subpanel', 'runtime-override-summary', 'runtime-override-row', 'runtime-source-badge', 'runtime-apply-panel', 'runtime-group-subsection', 'http-settings-persistent-summary', 'java-env-settings-fields']) {
      const definedIn = Object.entries(componentStylesheets)
        .filter(([, css]) => new RegExp(`\\.${className}(?![\\w-])`).test(css))
        .map(([file]) => file)
      expect(definedIn.length, className).toBeGreaterThan(0)
      expect(definedIn.some(file => imported.has(file)), `${className} (defined in ${definedIn.join(', ')})`).toBe(true)
    }
  })

  it('words its helper copy for any scope, since it is mounted on scenario, test-wide and plan entry rows', () => {
    for (const [file, source] of Object.entries(groupEditorTreeSources)) {
      const visible = source.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
      expect(visible, file).not.toMatch(/for this group/i)
    }
  })

  it('styles the classes the override fields, group editor and debugger panel add, in stylesheets those components load', async () => {
    const overrideFieldsCss = await readStylesheet('runtime-settings/ScenarioOverrideFields.css')
    const debugPanelCss = await readStylesheet('DebugSessionOverridesPanel.css')
    const defines = (css: string, className: string) => new RegExp(`\\.${className}(?![\\w-])[^{]*\\{`).test(css)
    expect(overrideFieldsSource).toMatch(/^import '\.\/ScenarioOverrideFields\.css'/m)
    expect(debugPanelSource).toMatch(/^import '\.\/DebugSessionOverridesPanel\.css'/m)
    for (const className of ['scenario-browser-grid-wide', 'runtime-override-kv-removed', 'runtime-override-kv-warning', 'runtime-override-active-banner', 'runtime-override-secret-reference', 'runtime-override-panel-label']) {
      expect(defines(overrideFieldsCss, className), className).toBe(true)
    }
    for (const className of ['debug-session-override-fields', 'debug-session-header-overrides', 'debug-session-header-add', 'debug-session-overrides-actions', 'debug-session-promote-preview']) {
      expect(defines(debugPanelCss, className), className).toBe(true)
    }
    // A wide field spans the whole field grid; the debugger's notes and header block span its two columns.
    expect(overrideFieldsCss).toMatch(/\.scenario-browser-grid-wide\s*\{\s*grid-column:\s*1\s*\/\s*-1;/)
    expect(debugPanelCss).toMatch(/\.debug-session-override-fields > \.debug-session-header-overrides[^{]*\{\s*grid-column:\s*1\s*\/\s*-1;/)
    // The Apply button uses the shared button styles, not an undefined class.
    expect(groupEditorSource).not.toMatch(/className="primary-button"/)
  })

  it('names the open state of every Author section toggle and hides its chevron from assistive technology', () => {
    let toggles = 0
    for (const [file, source] of Object.entries(authorSectionSources)) {
      for (const match of source.matchAll(/<button (?:type="button" )?className="section-toggle"([^>]*)>([\s\S]*?)<\/button>/g)) {
        toggles += 1
        expect(match[1], file).toMatch(/aria-expanded=\{/)
        expect(match[2], file).toMatch(/<span className="chevron" aria-hidden="true">/)
      }
    }
    expect(toggles).toBeGreaterThanOrEqual(21)
  })
})
