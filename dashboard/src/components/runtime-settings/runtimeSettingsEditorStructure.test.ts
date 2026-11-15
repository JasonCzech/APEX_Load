import { describe, expect, it } from 'vitest'
import { RUNTIME_SETTINGS_SURFACE_MODES } from './canonicalRuntimeTaxonomy'
import authorViewSource from '../ScriptRuntimeSettingsView.tsx?raw'
import groupEditorSource from '../RuntimeSettingsGroupEditor.tsx?raw'

// The canonical editor shell and its rail are a header the surfaces mount
// around their own field bodies; the Author view wraps itself in the shell.

const sharedSources = import.meta.glob<string>(['./*.{ts,tsx}', '!./*.test.{ts,tsx}'], { query: '?raw', import: 'default', eager: true })
const groupEditorTreeSources = import.meta.glob<string>(['../RuntimeSettingsGroupEditor.tsx', '../runtimeTabs/*.tsx', '!../runtimeTabs/*.test.tsx'], { query: '?raw', import: 'default', eager: true })
const appSources = import.meta.glob<string>(['../../**/*.tsx', '!../../**/*.test.tsx', '!../../test/**'], { query: '?raw', import: 'default', eager: true })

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
    for (const section of ['ScriptConfig', 'ThinkTime', 'Pacing', 'RunLogic', 'ErrorHandling', 'HttpTransport', 'BrowserEmulation', 'JavaVuser', 'Logging']) {
      expect(authorViewSource).toContain(`<${section}RuntimeSection`)
    }
  })

  it('renders each canonical group panel of the scenario editor from its own tab component', () => {
    for (const component of ['TargetIdentityOverrideTab', 'ThinkTimeOverrideTab', 'PacingOverrideTab', 'RunLogicOverrideTab', 'ErrorsLoggingOverrideTab', 'HttpTransportOverrideTab', 'BrowserEmulationOverrideTab', 'SoapOverrideTab']) {
      expect(groupEditorSource).toContain(`<${component}`)
    }
  })

  it('has no section tab list beside the canonical groups in the Author view or the scenario editor', () => {
    for (const source of [authorViewSource, groupEditorSource]) {
      expect(source).not.toMatch(/role="tab"/)
      expect(source).not.toMatch(/<TabList\b/)
    }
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
})
