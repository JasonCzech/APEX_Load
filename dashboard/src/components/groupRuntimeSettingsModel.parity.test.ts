import { describe, expect, it } from 'vitest'

import { COMMAND_CENTER_PATCH_FIELD_KEYS } from './groupRuntimeSettingsModel'

function goMapKeys(source: string, pattern: RegExp): string[] {
  const body = pattern.exec(source)?.[1]
  expect(body, String(pattern)).toBeDefined()
  return Array.from(body!.matchAll(/"([a-z_]+)":\s*true/g), match => match[1])
}

// The Go sources are read at run time, so the dashboard build needs no copy of them.
async function commandCenterGoFieldKeys(): Promise<string[]> {
  // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  const read = (relative: string) => readFileSync(new URL(`../../../${relative}`, import.meta.url), 'utf8') as string
  const shared = goMapKeys(read('pkg/api/handlers_scenario_runtime.go'), /var runtimeOverrideFieldKeys = map\[string\]bool\{([\s\S]*?)\n\}/)
  const extra = goMapKeys(read('pkg/api/handlers_test_group_settings.go'), /var commandCenterRuntimeFieldKeys = func\(\) map\[string\]bool \{\s*keys := map\[string\]bool\{([^}]*)\}/)
  return Array.from(new Set([...shared, ...extra]))
}

describe('Command Center PATCH field keys parity with pkg/api', () => {
  it('lists exactly the field keys the backend accepts from the run view', async () => {
    const goKeys = await commandCenterGoFieldKeys()
    expect(goKeys.length).toBeGreaterThan(20)
    expect([...COMMAND_CENTER_PATCH_FIELD_KEYS].sort()).toEqual(goKeys.sort())
  })
})
