import { describe, expect, it } from 'vitest'
import { RUNTIME_PROTOCOL_OVERRIDE_SECTIONS } from './runtimeSettingsModel'

// Runtime override rows may be PARTIAL: override_fields lists the only paths the row applies
// (pkg/api/runtime_overrides.go), while a v1 row applies every section it carries whole. A
// display or baseline read of `row.pacing` (or any other section or compact alias) ignores that
// and shows a partial row's few leaves as the whole section. Display code therefore reads override
// rows only through the shared resolvers in runtimeSettingsModel.ts (resolveRuntimeRowsValue,
// effectiveRuntimeSection, runtimeSectionSource, runtimeRowCoversPath, runtimeBrowserSettings)
// or the thin wrappers over them (runtimeLayerValue / runtimeLayerSection in newTestRunModel.ts).
// A v1-only write path that must touch a section directly is marked `runtime-row-v1-write`.

async function files() {
  // @ts-expect-error Source contracts run in Node; application sources omit Node types.
  return await import('node:fs')
}

// Every non-test source under src/components that mentions an override row is guarded, so a new
// display component is covered without anyone listing it. A file that reads sections directly by
// design is exempt only with a written reason; an exemption naming a file that no longer exists
// (or no longer mentions a row) fails, so the list cannot rot.
const ROW_MENTION = /runtime_settings|runtimeSettings|RuntimeSettingsOverride/
const EXEMPT: Record<string, string> = {
  'runtimeSettingsModel.ts': 'the shared resolvers and the row/draft converters themselves',
  'RuntimeSettingsGroupEditor.tsx': 'the override row editor binds inputs to the leaves of the row it edits; inherited values come from the resolvers',
  'scenarioDraftUtils.ts': 'the v1 writer that turns form drafts into wire rows and stored rows back into drafts',
  'runtimeSettingsApply.ts': 'apply-to-groups merges rows section by section, with partial rows handled through override_fields',
  'runtime-settings/protocolCredentialLeaves.ts': 'the credential classifier walks every leaf a row carries, listed or not, on purpose',
  'runtime-settings/copyCredentialLeaves.ts': 'the credential classifier walks every leaf a row carries, listed or not, on purpose',
  // groupRuntimeSettingsModel.ts reads sections by presence, but only of (a) the server's fully
  // resolved effective_settings projection (GroupRuntimeSettingsDialog's "Effective value" column),
  // which is a ScriptConfig view and never an override row, and (b) the dialog's save diff, which
  // compares two payloads the dialog itself built field by field. Neither reads a stored partial
  // row as a whole section; layer sources go through runtimeRowCoversPath.
  'groupRuntimeSettingsModel.ts': 'reads only the resolved effective_settings projection and its own save diff',
}

/** Non-test .ts/.tsx files under src/components (relative paths) that mention an override row. */
async function rowSourceFiles(): Promise<Map<string, string>> {
  const fs = await files()
  const root = new URL('./', import.meta.url)
  const sources = new Map<string, string>()
  for (const entry of fs.readdirSync(root, { recursive: true }) as string[]) {
    const file = entry.split('\\').join('/')
    if (!/\.tsx?$/.test(file) || /\.(test|spec)\.tsx?$/.test(file) || file.endsWith('.d.ts')) continue
    const source = fs.readFileSync(new URL(file, root), 'utf8') as string
    if (ROW_MENTION.test(source)) sources.set(file, source)
  }
  return sources
}

// A call argument list with at most one level of nested parentheses.
const CALL_ARGS = String.raw`\((?:[^()]|\([^()]*\))*\)`
// Identifiers that hold an override row in these files, the generic row and merge-result names
// (settings, row, layer, merged, stored, base, override, current, groupRow, payload), and the
// helpers that build or merge a row. `draft` is left out on purpose: it names form drafts (whose
// iterations or log_level fields are not row sections) far more often than rows. `current` after
// a dot is a React ref, not a row.
const ROW = String.raw`(?:\b(?:runtime_settings|runtimeSettings|runtime_overrides|rootRuntime|groupRuntime|scenarioRuntime|overrideRuntime|effectiveRootRuntime|effective|test_runtime_settings|settings|row|layer|merged|stored|base|override|groupRow|payload)\b|(?<![\w$.])current\b|\b(?:runtimeSettingsFromForm|overrideFromRuntimeDraft|mergeRuntimeSettingsForRun)${CALL_ARGS})`
// Every override section and compact alias; the native protocol sections come from the model, so a
// new one is guarded the day it is added.
const SECTION_NAMES = [
  'pacing', 'think_time', 'error_handling', 'transaction_sla', 'log', 'log_level', 'run_logic', 'iterations', 'auto_transactions',
  'http', 'soap', 'browser_config', 'browser', 'browser_emulation', 'results', 'web_runtime', 'websocket',
  'java_vuser', 'base_url', 'env', 'redaction_rules', ...RUNTIME_PROTOCOL_OVERRIDE_SECTIONS,
]
const SECTION = `(?:${SECTION_NAMES.join('|')})`
const DIRECT_SECTION_READ = new RegExp([
  // row.pacing / row?.pacing
  String.raw`${ROW}\??\.${SECTION}\b`,
  // row['pacing'] / row?.['pacing']
  String.raw`${ROW}(?:\?\.)?\[\s*['"\x60]${SECTION}['"\x60]\s*\]`,
  // const { pacing } = row
  String.raw`\{[^}]*\b${SECTION}\b[^}]*\}\s*=\s*(?:[\w$]+\??\.)*${ROW}`,
].join('|'))
const MARKER = 'runtime-row-v1-write'
// The masked script-settings projection (a ScriptConfig view, never an override row).
const PROJECTION_MARKER = 'runtime-settings-projection'
const MARKERS = [MARKER, PROJECTION_MARKER]

/** Lines that read a section directly. A line carrying a marker is exempt, as is every line
 * between `// <marker>-begin` and `// <marker>-end` (a whole v1 write helper). */
function directSectionReads(source: string): string[] {
  let exemptBlock = false
  const hits: string[] = []
  source.split('\n').forEach((line, index) => {
    if (MARKERS.some(marker => line.includes(`${marker}-begin`))) { exemptBlock = true; return }
    if (MARKERS.some(marker => line.includes(`${marker}-end`))) { exemptBlock = false; return }
    if (exemptBlock) return
    const trimmed = line.trim()
    if (trimmed.startsWith('//') || trimmed.startsWith('*') || trimmed.startsWith('/*')) return
    if (MARKERS.some(marker => line.includes(marker))) return
    if (DIRECT_SECTION_READ.test(line)) hits.push(`${index + 1}: ${trimmed}`)
  })
  return hits
}

describe('runtime override display reads', () => {
  it('flags a direct section read and spares resolver calls', () => {
    expect(directSectionReads('const p = group.runtime_settings?.pacing')).toHaveLength(1)
    expect(directSectionReads('const t = effective?.think_time ?? x')).toHaveLength(1)
    expect(directSectionReads('formatPacing(runtimeSettingsFromForm(form).pacing)')).toHaveLength(1)
    expect(directSectionReads("effectiveRuntimeSection('pacing', [group.runtime_settings, test.runtime_settings])")).toHaveLength(0)
    expect(directSectionReads('const p = effectiveRuntime.pacing')).toHaveLength(0)
    expect(directSectionReads(`settings.pacing = next // ${MARKER}`)).toHaveLength(0)
  })

  it('flags destructuring, bracket access, generic row names and row-building calls', () => {
    expect(directSectionReads('const { pacing } = group.runtime_settings')).toHaveLength(1)
    expect(directSectionReads('const { think_time: t, log } = row')).toHaveLength(1)
    expect(directSectionReads("const p = row['pacing']")).toHaveLength(1)
    expect(directSectionReads('const p = layer?.["error_handling"]')).toHaveLength(1)
    expect(directSectionReads('const p = settings.run_logic')).toHaveLength(1)
    expect(directSectionReads('overrideFromRuntimeDraft(runtimeSettingsFromForm(form))?.error_handling')).toHaveLength(1)
    expect(directSectionReads('const { label } = settings')).toHaveLength(0)
    expect(directSectionReads('const p = rowCount.pacing')).toHaveLength(0)
  })

  it('exempts a marked block and nothing after it', () => {
    const block = [`// ${MARKER}-begin`, 'settings.run_logic = { ...settings.run_logic }', `// ${MARKER}-end`, 'const p = settings.pacing'].join('\n')
    expect(directSectionReads(block)).toEqual(['4: const p = settings.pacing'])
  })

  it('flags the native protocol sections, merge results and merged-row calls', () => {
    for (const section of RUNTIME_PROTOCOL_OVERRIDE_SECTIONS) {
      expect(directSectionReads(`const k = group.runtime_settings?.${section}`)).toHaveLength(1)
    }
    expect(directSectionReads('show(merged.pacing)')).toHaveLength(1)
    expect(directSectionReads('const p = mergeRuntimeSettingsForRun(a, b)?.pacing')).toHaveLength(1)
    expect(directSectionReads('const h = groupRow.http')).toHaveLength(1)
    expect(directSectionReads('const e = current?.error_handling')).toHaveLength(1)
    expect(directSectionReads('iterations: currentRunRef.current?.iterations')).toHaveLength(0)
  })

  it('names only existing exempt files that still mention an override row', async () => {
    const sources = await rowSourceFiles()
    expect(Object.keys(EXEMPT).filter(file => !sources.has(file))).toEqual([])
  })

  it('discovers the display surfaces without a hand-kept list', async () => {
    const sources = await rowSourceFiles()
    for (const file of ['NewTestPage.tsx', 'TestHub.tsx', 'DashboardPage.tsx', 'scenarioFormModel.ts', 'CreateTestGroupsEditor.tsx', 'GroupRuntimeSettingsDialog.tsx', 'runReport/RunExecutionDetails.tsx']) {
      expect(sources.has(file), file).toBe(true)
    }
  })

  it('every non-exempt source reads override sections only through the shared resolvers', async () => {
    const hits: Record<string, string[]> = {}
    for (const [file, source] of await rowSourceFiles()) {
      if (EXEMPT[file]) continue
      const found = directSectionReads(source)
      if (found.length > 0) hits[file] = found
    }
    expect(hits).toEqual({})
  })
})
