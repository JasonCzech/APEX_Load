import { describe, expect, it } from 'vitest'

// Durations are stored in milliseconds and every runtime settings surface
// edits them in milliseconds with a readable seconds hint, so the same value
// never reads 60 on one screen and 60000 on another.
const sources = import.meta.glob<string>(
  [
    './ScriptRuntimeSettings*.tsx',
    './KafkaRuntimeSection.tsx',
    './AppiumRuntimeFields.tsx',
    './HTTPReplayPolicyFields.tsx',
    './JavaEnvSettingsFields.tsx',
    './RuntimeSettingsGroupEditor.tsx',
    './NewTestPage.tsx',
    './SampleScriptImport.tsx',
    './runtimeTabs/*.tsx',
    './runtime-settings/*.tsx',
    '!./**/*.test.tsx',
  ],
  { query: '?raw', import: 'default', eager: true },
)

// Labels of fields the DSL stores in seconds (soap.ws_security.timestamp.ttl_seconds).
const SECONDS_FIELD_LABELS = ['Timestamp TTL (seconds)']

describe('runtime settings duration units', () => {
  it('labels no millisecond field in seconds on any editing surface', () => {
    const offenders: string[] = []
    for (const [path, source] of Object.entries(sources)) {
      source.split('\n').forEach((line, index) => {
        const where = `${path}:${index + 1}`
        // A seconds label on a millisecond-backed control, or a label helper asked for seconds.
        if (/<span>[^<]*\((s|seconds)\)[^<]*<\/span>/.test(line) && !/_seconds\b/.test(line) && !SECONDS_FIELD_LABELS.some(label => line.includes(label))) offenders.push(`${where} seconds label`)
        if (/_ms['"]?,\s*\{\s*unit:\s*'s'\s*\}|_ms',\s*'seconds'\)/.test(line)) offenders.push(`${where} seconds unit for a _ms path`)
        // The seconds input is kept only for fields stored in seconds.
        if (/<SecondsFromMillisecondsInput/.test(line) && !/_seconds\b/.test(line)) offenders.push(`${where} seconds input`)
      })
    }
    expect(offenders).toEqual([])
  })
})
