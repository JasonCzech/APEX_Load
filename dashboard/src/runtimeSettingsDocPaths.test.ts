import { describe, expect, it } from 'vitest'
import { RUNTIME_CONFIG_GROUPS } from './types/generated/runtimeConfigCatalog'

// The guides name where a runtime setting lives the way the UI does: Runtime
// settings › <canonical group> [› sub-section]. The seven canonical groups are
// the navigation; the older top-level sections survive only as sub-sections
// inside a group, so a guide must never send a reader to one of them first.
const guides = import.meta.glob<string>(
  ['../../docs/*.md', '../../docs/guides/*.md', '../../README.md'],
  { query: '?raw', import: 'default', eager: true },
)

const CANONICAL_LABELS = RUNTIME_CONFIG_GROUPS.map(group => group.label)

// "Runtime settings ›", "Runtime Settings →", "runtime settings >", "Runtime settings ->", optionally bold.
const PATH_START = /\*{0,2}runtime[ -]settings\*{0,2}\s*(?:›|→|->|>)\s*\*{0,2}/gi

// Top-level sections the canonical groups replaced. In a sentence about runtime
// settings they read as a place to go, which no longer exists.
const RETIRED_SECTIONS = [
  'Script Configuration',
  'HTTP Transport',
  'Web HTTP/HTML Compatibility',
  'Iteration Pacing',
  'Web/HTTP',
  'Browser Emulation',
]

function flatten(text: string): string {
  return text.replace(/\s+/g, ' ')
}

/**
 * The prose sentences of a guide. Table rows are left out: the runtime settings
 * parity tables name the source tool's own sections (LoadRunner's Run Logic,
 * Browser Emulation), which are not places in this product.
 */
function sentences(text: string): string[] {
  const prose = text.split('\n').filter(line => !line.trimStart().startsWith('|')).join('\n')
  return flatten(prose).split(/(?<=[.!?])\s+(?=[A-Z*`[(])/)
}

function runtimeSettingsPathOffenders(name: string, text: string): string[] {
  const offenders: string[] = []
  const flat = flatten(text)
  for (const match of flat.matchAll(PATH_START)) {
    const rest = flat.slice((match.index ?? 0) + match[0].length)
    if (!CANONICAL_LABELS.some(label => rest.startsWith(label))) offenders.push(`${name}: "${flat.slice(match.index, (match.index ?? 0) + match[0].length + 40)}"`)
  }
  for (const sentence of sentences(text)) {
    if (!/runtime[ -]settings/i.test(sentence)) continue
    for (const retired of RETIRED_SECTIONS) {
      const pattern = new RegExp(`(?:^|[^A-Za-z])\\*{0,2}${retired.replace(/[/]/g, '\\/')}\\*{0,2}(?![A-Za-z])`)
      if (pattern.test(sentence)) offenders.push(`${name}: "${retired}" in "${sentence.slice(0, 160)}"`)
    }
  }
  return offenders
}

describe('runtime settings locations in the guides', () => {
  it('names a canonical group first in every runtime settings path and no retired section', () => {
    const offenders = Object.entries(guides).flatMap(([path, text]) => runtimeSettingsPathOffenders(path.split('/').slice(-2).join('/'), text))
    expect(offenders).toEqual([])
  })

  it('flags the retired section paths the guides used to give', () => {
    expect(runtimeSettingsPathOffenders('guide', 'Set it in Runtime Settings → HTTP Transport → Connection.')).toHaveLength(2)
    expect(runtimeSettingsPathOffenders('guide', 'The editor exposes these fields in Runtime Settings > Run Logic:')).toHaveLength(1)
    expect(runtimeSettingsPathOffenders('guide', 'Tabs: **Runtime settings** (including Script Configuration).')).toHaveLength(1)
    expect(runtimeSettingsPathOffenders('guide', 'the **Source IPs** field on the **Web/HTTP** tab of the scenario runtime-settings group editor.')).toHaveLength(1)
    expect(runtimeSettingsPathOffenders('guide', 'Set it in Runtime settings › Errors, logging & diagnostics › Logging.')).toEqual([])
    expect(runtimeSettingsPathOffenders('guide', 'Set it in Runtime\nsettings › Transport &\nconnections.')).toEqual([])
  })
})
