import { describe, expect, it } from 'vitest'
import { RUNTIME_CONFIG_GROUPS } from '../types/generated/runtimeConfigCatalog'

// Runtime settings surfaces name their tabs and sections in sentence case and
// in the user's words, so one tab reads the same in every editor that points
// to it, and nothing on screen says how the settings are stored.
const runtimeSurfaces = import.meta.glob<string>(
  [
    './runtime-settings/*.ts',
    './runtime-settings/*.tsx',
    './runtimeTabs/*.tsx',
    './ScriptRuntimeSettings*.tsx',
    './RuntimeSettingsGroupEditor.tsx',
    './ImportRuntimeSettingsTable.tsx',
    './ImportSettingsContext.tsx',
    './importRuntimeSettingsModel.ts',
    './GroupRuntimeSettingsDialog.tsx',
    './TestExecutionScenarioPreview.tsx',
    './DebugSessionOverridesPanel.tsx',
    './ScriptReplayDebuggerView.tsx',
    './SampleScriptImport.tsx',
    './JavaClasspathResolver.tsx',
    './runReport/RunExecutionDetails.tsx',
    './TestExecutionManifestCard.tsx',
    './ExecutionPlansPanel.tsx',
    './HttpRequestDefaultsEditor.tsx',
    '!./**/*.test.ts',
    '!./**/*.test.tsx',
  ],
  { query: '?raw', import: 'default', eager: true },
)
// The Command Center opens the runtime settings of a group by name.
const entryPoints = import.meta.glob<string>(['./CommandCenterPrototype.tsx'], { query: '?raw', import: 'default', eager: true })

// Every component that points the user to a runtime setting from elsewhere
// (readiness notes, empty states, assists). The import coverage reports name
// the source tool's own sections and are not runtime settings surfaces.
const allComponents = import.meta.glob<string>(
  [
    './**/*.ts',
    './**/*.tsx',
    '!./**/*.test.ts',
    '!./**/*.test.tsx',
    '!./EnterpriseArchiveImport.tsx',
    '!./ScriptImportReviewView.tsx',
  ],
  { query: '?raw', import: 'default', eager: true },
)

// The old Title Case names of the runtime settings tab, its sections and the
// think time assists. JMeter's own element is "HTTP Request Defaults".
const OLD_REFERENCE_NAMES = /Runtime Settings|Script Configuration|(?<!HTTP )Request Defaults|Think Time (?:After|Defaults)|Normalize Think Time/

// A path into the runtime settings tab, as in "Runtime settings › Think time".
const RUNTIME_SETTINGS_PATH = /Runtime settings\s*[›→]\s*([^.'"`<;(]+)/g

// String literals and JSX text on one line (up to the next tag or expression).
const SHOWN_TEXT = /'(?:[^'\\\n]|\\.)*'|"(?:[^"\\\n]|\\.)*"|`(?:[^`\\\n]|\\.)*`|>[^<>{}\n]+[<{]/g

const TITLE_CASE_NAMES = /HTTP Transport|Session &(?:amp;)? ?Cache|Request Defaults|Browser Emulation|Runtime Settings|Session Variables|Primary Sample|Sample Response|Import Assets|Input Format|Script Details|Java Vuser/
const STORAGE_JARGON = /\bcanonical\s+[a-z]|lower layer|run snapshot/i

function offenders(sources: Record<string, string>, pattern: RegExp): string[] {
  const found: string[] = []
  for (const [path, source] of Object.entries(sources)) {
    source.split('\n').forEach((line, index) => {
      const trimmed = line.trim()
      if (trimmed.startsWith('//') || trimmed.startsWith('*') || trimmed.startsWith('/*') || trimmed.startsWith('import ')) return
      for (const text of line.match(SHOWN_TEXT) ?? []) {
        if (pattern.test(text)) found.push(`${path}:${index + 1} ${text}`)
      }
    })
  }
  return found
}

describe('runtime settings copy', () => {
  it('names tabs, sections and fields in sentence case on every runtime surface and entry point', () => {
    expect(offenders({ ...runtimeSurfaces, ...entryPoints }, TITLE_CASE_NAMES)).toEqual([])
  })

  it('points to the runtime settings tab by the names it shows, from every component', () => {
    expect(offenders(allComponents, OLD_REFERENCE_NAMES)).toEqual([])
  })

  it('names a canonical group first in every path into the runtime settings tab', () => {
    const groups = RUNTIME_CONFIG_GROUPS.map(group => group.label as string)
    const wrong: string[] = []
    for (const [path, source] of Object.entries(allComponents)) {
      for (const match of source.replace(/&amp;/g, '&').matchAll(RUNTIME_SETTINGS_PATH)) {
        const target = match[1].trim()
        if (!groups.some(group => target.startsWith(group))) wrong.push(`${path}: ${match[0]}`)
      }
    }
    expect(wrong).toEqual([])
  })

  it('never shows storage terms (canonical groups, lower layers, run snapshots) on a runtime surface', () => {
    expect(offenders(runtimeSurfaces, STORAGE_JARGON)).toEqual([])
  })
})
