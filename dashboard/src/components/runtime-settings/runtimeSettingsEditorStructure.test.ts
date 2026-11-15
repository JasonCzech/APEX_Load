import { describe, expect, it } from 'vitest'
import { RUNTIME_SETTINGS_SURFACE_MODES } from './canonicalRuntimeTaxonomy'
import authorViewSource from '../ScriptRuntimeSettingsView.tsx?raw'
import groupEditorSource from '../RuntimeSettingsGroupEditor.tsx?raw'

// The canonical editor shell and its rail are a header the surfaces mount
// around their own field bodies; the Author view wraps itself in the shell.

const sharedSources = import.meta.glob<string>(['./*.{ts,tsx}', '!./*.test.{ts,tsx}'], { query: '?raw', import: 'default', eager: true })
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
})
