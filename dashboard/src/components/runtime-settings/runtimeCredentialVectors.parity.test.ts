import { describe, expect, it } from 'vitest'

import type { PartialRuntimeSettingsOverride } from '../../types/runtimeSettings'
import { draftTypedCredentialPaths, scenarioFormRuntimeRows, withoutRedactionMasks } from '../draftCredentialGuard'
import { planEntryTypedCredentialPaths } from '../executionPlanRuntimeSecrets'
import { planEntryRuntimeSecretError } from '../executionPlanRuntimeSecrets'
import { freeTextSecretBearing, hasCredentialShapedText, isCredentialShapedValue, protocolCredentialFieldPaths } from './protocolCredentialLeaves'
import {
  isRuntimeSensitiveEnvKey,
  isRuntimeSensitiveHeader,
  isRuntimeSensitiveMetadataName,
  isRuntimeSensitiveName,
  isRuntimeSensitivePropertyName,
} from './runtimeCredentialNames'

interface CredentialVectors {
  plan_rows: { name: string, typed_paths: string[], row: PartialRuntimeSettingsOverride }[]
  header_names: { name: string, sensitive: boolean }[]
  env_names: { name: string, sensitive: boolean }[]
  free_text: { key: string, value: string, capability?: boolean, carries: boolean }[]
  env_values: { value: string, sensitive: boolean, server_only?: boolean }[]
  mask_sentinels: { value: string, carries: boolean }[]
  credential_shaped_text: { value: string, shaped: boolean }[]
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
  // Every row: the dashboard mirrors the plan write rule itself (a row's
  // cli: false only leaves it out of the apexctl check).
  it('flags the same plan entry paths as the server', async () => {
    const vectors = await loadVectors()
    for (const vector of vectors.plan_rows) {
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

  it('classifies free-text protocol values like the server', async () => {
    const vectors = await loadVectors()
    expect(vectors.free_text.length).toBeGreaterThan(0)
    for (const vector of vectors.free_text) {
      expect(freeTextSecretBearing(vector.key, vector.value, vector.capability ?? false), `${vector.key}=${vector.value}`).toBe(vector.carries)
    }
  })

  // Go trimming (U+0085 trimmed, U+FEFF kept), Go case folding (U+0130 is i),
  // one ASCII space after a scheme and byte lengths, as credentialShapedEnvText.
  it('classifies credential-shaped text exactly like the server\'s first env value rules', async () => {
    const vectors = await loadVectors()
    expect(vectors.credential_shaped_text.length).toBeGreaterThan(0)
    for (const vector of vectors.credential_shaped_text) {
      expect(hasCredentialShapedText(vector.value), JSON.stringify(vector.value)).toBe(vector.shaped)
    }
  })

  // A server-only shape (a JWT, a high-entropy token found by scrub.Value)
  // is deliberately not mirrored: the server refuses it at save.
  it('classifies env value shapes like the server, except the server-only ones', async () => {
    const vectors = await loadVectors()
    expect(vectors.env_values.length).toBeGreaterThan(0)
    for (const vector of vectors.env_values) {
      expect(isCredentialShapedValue(vector.value), vector.value).toBe(vector.server_only ? false : vector.sensitive)
    }
  })

  // The plan write rule refuses a typed value at a secret leaf and a URL with
  // literal userinfo at any credential leaf of the controller's HTTP, SOAP
  // and browser leaf inventory (a credential-shaped username included), and
  // nothing at a plain leaf or for a plain username.
  it('flags the leaves of the server\'s leaf inventory like the plan write rule', async () => {
    // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const source = readFileSync(new URL('../../../../pkg/api/testdata/runtime_credential_leaves.json', import.meta.url), 'utf8') as string
    const inventory = JSON.parse(source) as { leaves: Record<string, string>, catalog_secrets: string[] }
    const leaves = inventory.leaves
    expect(Object.keys(leaves).length).toBeGreaterThan(20)
    expect(inventory.catalog_secrets.length).toBeGreaterThan(10)
    const rowWith = (path: string, value: string): PartialRuntimeSettingsOverride => {
      let leaf: unknown = value
      for (const segment of path.split('.').reverse()) {
        leaf = /^\d+$/.test(segment) ? [leaf] : { [segment]: leaf }
      }
      return leaf as PartialRuntimeSettingsOverride
    }
    const typed = 'typed-leaf-4471'
    for (const [path, leafClass] of Object.entries(leaves)) {
      expect(planEntryTypedCredentialPaths(rowWith(path, typed)).length > 0, `${path} (${leafClass}) typed`).toBe(leafClass === 'secret')
      expect(planEntryTypedCredentialPaths(rowWith(path, `https://ops:${typed}@leaf.example.test/`)).length > 0, `${path} (${leafClass}) url`).toBe(leafClass !== 'plain')
    }
    // Every config catalog field flagged Secret, native protocol sections
    // included, is refused typed.
    for (const path of inventory.catalog_secrets) {
      expect(planEntryTypedCredentialPaths(rowWith(path, typed)).length > 0, `${path} (catalog secret) typed`).toBe(true)
    }
    // The draft guard refuses, in the scenario's row and in a group's,
    // exactly what the plan rule refuses.
    for (const path of [...Object.keys(leaves), ...inventory.catalog_secrets]) {
      for (const value of [typed, `https://ops:${typed}@leaf.example.test/`]) {
        const planRefuses = planEntryTypedCredentialPaths(rowWith(path, value)).length > 0
        for (const form of [{ runtime_settings: rowWith(path, value), groups: [] }, { groups: [{ name: 'g', runtimeSettings: rowWith(path, value) }] }]) {
          expect(draftTypedCredentialPaths(scenarioFormRuntimeRows(form)).length > 0, `${path}=${value} draft`).toBe(planRefuses)
        }
      }
    }
  })

  // The draft guard drops exactly the strings the server calls a redaction
  // placeholder, in a member and in a list.
  it('drops the redaction placeholder like the server', async () => {
    const vectors = await loadVectors()
    expect(vectors.mask_sentinels.length).toBeGreaterThan(0)
    for (const vector of vectors.mask_sentinels) {
      const stripped = withoutRedactionMasks({ leaf: vector.value, list: [vector.value] })
      expect('leaf' in stripped, vector.value).toBe(!vector.carries)
      expect(stripped.list[0] === '', vector.value).toBe(vector.carries)
    }
  })

  it('classifies separated credential names alike in every letter case', () => {
    for (const name of ['X-RapidAPI-Key', 'Ocp-Apim-Subscription-Key', 'x-functions-key', 'SIGNING_KEY', 'client-secret']) {
      for (const spelling of [name, name.toLowerCase(), name.toUpperCase()]) {
        expect(isRuntimeSensitiveName(spelling), spelling).toBe(true)
      }
    }
    for (const name of ['Idempotency-Key', 'Sec-WebSocket-Key', 'partition.key', 'sort_key', 'X-Request-Id']) {
      for (const spelling of [name, name.toLowerCase(), name.toUpperCase()]) {
        expect(isRuntimeSensitiveName(spelling), spelling).toBe(false)
      }
    }
  })
})

// pkg/api runtimeSettingNameCarriesCredential / runtimeMetadataNameCarriesCredential:
// in a protocol property key or a gRPC metadata name, a bare session or auth
// word names a session or auth setting, and the server stores such a value
// as a plain literal (run_restore_runtime_literals_test.go
// TestRunRestoreKeepsNonCredentialProtocolSettings).
describe('session and auth setting names in protocol properties and metadata', () => {
  const jmsRow = {
    jms: { properties: { Solace_JMS_Authentication_Scheme: 'AUTHENTICATION_SCHEME_BASIC' } },
    override_fields: ['jms.properties'],
  } as unknown as PartialRuntimeSettingsOverride
  const grpcRow = {
    grpc: { metadata: { 'x-session-affinity': 'blue' } },
    override_fields: ['grpc.metadata'],
  } as unknown as PartialRuntimeSettingsOverride
  const envRow = {
    env: { SESSION_TIMEOUT_MS: '30000' },
    override_fields: ['env.SESSION_TIMEOUT_MS'],
  } as unknown as PartialRuntimeSettingsOverride

  it('narrows bare session and auth words, keeping credential nouns beside them', () => {
    for (const name of ['Solace_JMS_Authentication_Scheme', 'session.timeout.ms', 'session_id', 'auth_mode', 'tokenUrl']) {
      expect(isRuntimeSensitivePropertyName(name), name).toBe(false)
    }
    for (const name of ['session_token', 'sessionToken', 'auth_token', 'Solace_JMS_SSL_TrustStorePassword', 'SESSION_TOKEN']) {
      expect(isRuntimeSensitivePropertyName(name), name).toBe(true)
    }
    for (const name of ['x-session-affinity', 'x-auth-request-user', 'X-Session-Affinity']) {
      expect(isRuntimeSensitiveMetadataName(name), name).toBe(false)
      // An HTTP header keeps the header rule.
      expect(isRuntimeSensitiveHeader(name), name).toBe(true)
    }
    for (const name of ['x-session-token', 'x-session-id', 'X-Session-Id', 'authorization', 'cookie', 'x-rapidapi-key']) {
      expect(isRuntimeSensitiveMetadataName(name), name).toBe(true)
    }
    // A unit after a property word keeps an env name a property.
    expect(isRuntimeSensitiveEnvKey('SESSION_TIMEOUT_MS')).toBe(false)
    expect(isRuntimeSensitiveEnvKey('SESSION_TOKEN')).toBe(true)
  })

  it('still flags real credential names in a plan entry', () => {
    expect(planEntryTypedCredentialPaths({ grpc: { metadata: { 'x-session-token': 'abc123' } } } as unknown as PartialRuntimeSettingsOverride)).toEqual(['grpc.metadata.x-session-token'])
    expect(planEntryTypedCredentialPaths({ jms: { properties: { session_token: 'abc123' } } } as unknown as PartialRuntimeSettingsOverride)).toEqual(['jms.properties.session_token'])
    expect(planEntryTypedCredentialPaths({ grpc: { metadata: { 'x-region': 'blue' } } } as unknown as PartialRuntimeSettingsOverride)).toEqual([])
  })

  it('accepts the server-accepted names in a plan entry, a draft and Apply to groups', () => {
    for (const row of [jmsRow, grpcRow, envRow]) {
      expect(planEntryTypedCredentialPaths(row)).toEqual([])
      expect(planEntryRuntimeSecretError(row)).toBe('')
    }
    expect(draftTypedCredentialPaths([
      { path: 'group 1', row: jmsRow as unknown as Record<string, unknown> },
      { path: 'group 2', row: grpcRow as unknown as Record<string, unknown> },
      { path: 'group 3', row: envRow as unknown as Record<string, unknown> },
    ])).toEqual([])
    expect(protocolCredentialFieldPaths(jmsRow, 'jms')).toEqual([])
    expect(protocolCredentialFieldPaths(grpcRow, 'grpc')).toEqual([])
  })
})
