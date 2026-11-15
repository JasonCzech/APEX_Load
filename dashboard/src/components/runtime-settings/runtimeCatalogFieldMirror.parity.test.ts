import { describe, expect, it } from 'vitest'

import { getCanonicalGroupForPath } from './canonicalRuntimeTaxonomy'
import { RUNTIME_CATALOG_FIELDS } from './runtimeCatalogFieldMirror'

interface CatalogEntry {
  path: string
  group: string
  label: string
}

const GROUP_CONSTANTS: Record<string, string> = {
  ConfigGroupTargetIdentity: 'target_identity',
  ConfigGroupRunLogicPacing: 'run_logic_pacing',
  ConfigGroupThinkTime: 'think_time',
  ConfigGroupTransportConnections: 'transport_connections',
  ConfigGroupSecurityProxyAuth: 'security_proxy_auth',
  ConfigGroupProtocolBehaviorSession: 'protocol_behavior_session',
  ConfigGroupErrorsLoggingDiagnostics: 'errors_logging_diagnostics',
}

// The Go catalog is read at run time, so the dashboard build needs no copy of it.
async function loadCatalog(): Promise<CatalogEntry[]> {
  // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  const source = readFileSync(new URL('../../../../pkg/dsl/config_catalog.go', import.meta.url), 'utf8') as string
  const entries: CatalogEntry[] = []
  for (const match of source.matchAll(/\{\s*\n\s*Path:\s*"config\.([^"]+)",([\s\S]*?)\n\t\},/g)) {
    const body = match[2]
    const group = /\bGroup:\s*(\w+)/.exec(body)?.[1] ?? ''
    entries.push({ path: match[1], group: GROUP_CONSTANTS[group] ?? group, label: /\bLabel:\s*"([^"]*)"/.exec(body)?.[1] ?? '' })
  }
  expect(entries.length).toBe((source.match(/\bPath:\s*"config\./g) || []).length)
  return entries
}

describe('runtime catalog field mirror parity with pkg/dsl/config_catalog.go', () => {
  it('lists every catalog field with its label', async () => {
    const catalog = await loadCatalog()
    expect(Object.keys(RUNTIME_CATALOG_FIELDS).sort()).toEqual(catalog.map(entry => entry.path).sort())
    for (const entry of catalog) expect([entry.path, RUNTIME_CATALOG_FIELDS[entry.path][0]]).toEqual([entry.path, entry.label])
  })

  it('places every catalog field in its catalog group, mirroring a group only where the offline taxonomy has none', async () => {
    for (const entry of await loadCatalog()) {
      const offline = getCanonicalGroupForPath(entry.path)
      const mirrored = RUNTIME_CATALOG_FIELDS[entry.path][1]
      expect([entry.path, offline ?? mirrored]).toEqual([entry.path, entry.group])
      if (offline) expect([entry.path, mirrored]).toEqual([entry.path, undefined])
    }
  })
})
