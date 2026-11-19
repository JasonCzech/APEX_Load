// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import { assertDraftHasNoInlineCredentials } from './scenarioAuthoringDraft'
import { planEntryTypedCredentialPaths } from './executionPlanRuntimeSecrets'

describe('scenario draft bound value references', () => {
  it('the typed-credential classifier already accepts a bound-value env reference', () => {
    expect(planEntryTypedCredentialPaths({ env: { DB_USER: '{{secret.CRM_LOGIN:username}}' } })).toEqual([])
  })
  it('a draft whose group env holds only a bound-value reference can be saved', () => {
    const form = { name: 'S', groups: [{ name: 'g', script_id: 's', runtimeSettings: { env: { DB_USER: '{{secret.CRM_LOGIN:username}}' }, override_fields: ['env'] } }] }
    expect(() => assertDraftHasNoInlineCredentials(form)).not.toThrow()
  })
})
