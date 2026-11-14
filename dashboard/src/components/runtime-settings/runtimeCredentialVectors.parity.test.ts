import { describe, expect, it } from 'vitest'

import type { PartialRuntimeSettingsOverride } from '../../types/runtimeSettings'
import { planEntryTypedCredentialPaths } from '../executionPlanRuntimeSecrets'
import { isRuntimeSensitiveEnvKey, isRuntimeSensitiveHeader } from './runtimeCredentialNames'

interface CredentialVectors {
  plan_rows: { name: string, typed_paths: string[], client?: boolean, row: PartialRuntimeSettingsOverride }[]
  header_names: { name: string, sensitive: boolean }[]
  env_names: { name: string, sensitive: boolean }[]
}

// The server's vectors are read at run time (pkg/api reads the same file), so
// the client rule cannot drift from the plan write rule and the run-side
// protect pass without a failing test.
async function loadVectors(): Promise<CredentialVectors> {
  // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  const source = readFileSync(new URL('../../../../pkg/api/testdata/runtime_credential_vectors.json', import.meta.url), 'utf8') as string
  const vectors = JSON.parse(source) as CredentialVectors
  expect(vectors.plan_rows.length).toBeGreaterThan(0)
  return vectors
}

describe('runtime credential vectors shared with the server', () => {
  it('flags the same plan entry paths as the server', async () => {
    const vectors = await loadVectors()
    for (const vector of vectors.plan_rows.filter(row => row.client !== false)) {
      expect([...planEntryTypedCredentialPaths(vector.row)].sort(), vector.name).toEqual([...vector.typed_paths].sort())
    }
  })

  it('classifies header names like the server in every letter case', async () => {
    const vectors = await loadVectors()
    for (const vector of vectors.header_names) {
      for (const spelling of [vector.name, vector.name.toLowerCase(), vector.name.toUpperCase()]) {
        expect(isRuntimeSensitiveHeader(spelling), spelling).toBe(vector.sensitive)
      }
    }
  })

  it('classifies env names like the server', async () => {
    const vectors = await loadVectors()
    for (const vector of vectors.env_names) {
      expect(isRuntimeSensitiveEnvKey(vector.name), vector.name).toBe(vector.sensitive)
    }
  })
})
