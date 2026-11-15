import { describe, expect, it } from 'vitest'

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

// String literals and JSX text on one line.
const SHOWN_TEXT = /'(?:[^'\\\n]|\\.)*'|"(?:[^"\\\n]|\\.)*"|`(?:[^`\\\n]|\\.)*`|>[^<>{}\n]+</g

const TITLE_CASE_NAMES = /HTTP Transport|Session &(?:amp;)? ?Cache|Request Defaults|Browser Emulation|Runtime Settings|Session Variables|Primary Sample|Sample Response|Import Assets|Java Vuser/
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

  it('never shows storage terms (canonical groups, lower layers, run snapshots) on a runtime surface', () => {
    expect(offenders(runtimeSurfaces, STORAGE_JARGON)).toEqual([])
  })
})
