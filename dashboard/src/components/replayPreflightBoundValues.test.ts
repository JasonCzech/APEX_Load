import { describe, expect, it } from 'vitest'

import type { ReplayPreflight } from '../types/scripts'
import { buildLocalReplayPreflight, reconcileReplayPreflightSecretStatus } from './replayPreflightUtils'

// Even when the project
// secret status probe succeeds, reconcile lists the bound value key
// CRM_LOGIN:username (canonicalized CRM_LOGIN:USERNAME) as a missing project
// secret, because statuses only ever carry base secret names (the status
// endpoint refuses ':'), with the bound values nested inside.
describe('replay preflight bound value keys', () => {
  it('does not report a configured bound value of a configured secret as a missing project secret', () => {
    // The preflight the server returns after Check readiness / a debug start
    // (#394: ReplaySecretRefs uses RequiredSecretResolutionKeys).
    const serverPreflight: ReplayPreflight = {
      valid: true,
      action_count: 1,
      expected_action_count: 1,
      data_source_count: 0,
      parameter_count: 0,
      required_secrets: ['CRM_LOGIN', 'CRM_LOGIN:username'],
      missing_secrets: [],
      checks: [{ id: 'secrets', label: 'Secrets', status: 'pass', detail: '2 project secrets configured.' }],
    } as ReplayPreflight

    const reconciled = reconcileReplayPreflightSecretStatus(
      serverPreflight,
      [{ name: 'CRM_LOGIN', configured: true, bound_values: [{ name: 'username', value: 'svc_load' }] }],
      true,
    )

    expect(reconciled.missing_secrets).toEqual([])
    expect(reconciled.valid).toBe(true)
    expect(reconciled.checks?.find(check => check.id === 'secrets')?.status).toBe('pass')
  })
})

describe('replay preflight bound value keys: missing and wording', () => {
  const preflight = (required: string[]): ReplayPreflight => ({
    valid: true, action_count: 1, expected_action_count: 1, data_source_count: 0, parameter_count: 0,
    required_secrets: required, missing_secrets: [],
    checks: [{ id: 'secrets', label: 'Secrets', status: 'pass', detail: '' }],
  }) as ReplayPreflight

  it('keeps a bound value missing when the configured secret lacks the field', () => {
    const reconciled = reconcileReplayPreflightSecretStatus(preflight(['CRM_LOGIN', 'CRM_LOGIN:username']),
      [{ name: 'CRM_LOGIN', configured: true, bound_values: [{ name: 'domain', value: 'CORP' }] }], true)
    expect(reconciled.missing_secrets).toEqual(['CRM_LOGIN:username'])
    expect(reconciled.valid).toBe(false)
    expect(reconciled.checks?.find(check => check.id === 'secrets')?.detail)
      .toBe('Bound value not set: CRM_LOGIN:username (add it to the secret, or create the secret).')
  })

  it('accepts a key-level status in any spelling of the secret and field', () => {
    const reconciled = reconcileReplayPreflightSecretStatus(preflight(['crm.login:UserName']),
      [{ name: 'CRM_LOGIN:username', configured: true }], true)
    expect(reconciled.missing_secrets).toEqual([])
    expect(reconciled.checks?.find(check => check.id === 'secrets')?.detail).toBe('1 bound value configured.')
  })

  it('folds a bound value of a missing secret into that secret', () => {
    const reconciled = reconcileReplayPreflightSecretStatus(preflight(['CRM_LOGIN', 'CRM_LOGIN:username']), [], true)
    expect(reconciled.missing_secrets).toEqual(['CRM_LOGIN', 'CRM_LOGIN:username'])
    expect(reconciled.checks?.find(check => check.id === 'secrets')?.detail).toBe('Configure missing project secret: CRM_LOGIN.')
  })

  it('lists a bound value reference, not the secret, in a local preflight', () => {
    const local = buildLocalReplayPreflight({
      name: 'bound', version: '1', protocol: 'http', config: {},
      actions: [{ name: 'Call', type: 'request', target: '/', headers: { 'X-User': '{{secret.crm.login:UserName}}' } }],
    } as never)
    expect(local.required_secrets).toEqual(['CRM_LOGIN:username'])
  })
})
