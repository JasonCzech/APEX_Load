import { describe, expect, it } from 'vitest'

import {
  boundValueDrafts,
  boundValueDraftsIssue,
  boundValueNameIssue,
  boundValueRepeatingSecretValueIssue,
  newBoundValueDraft,
  parseSecretReferenceTarget,
  sameBoundValues,
  secretBoundValueReference,
  toBoundValues,
} from './secretBoundValues'

describe('secret bound values', () => {
  it('accepts plain identity names and refuses credential-looking or reserved ones like the controller', () => {
    for (const name of ['username', 'UserName', 'domain', 'client_id', 'clientId', 'tenant', 'email', 'accountName', 'region']) {
      expect(boundValueNameIssue(name), name).toBe('')
    }
    for (const name of ['password', 'api_key', 'token', 'client_secret', 'session_id', 'dbPassword', 'userpassword', 'adminpwd',
      'secretkey', 'privkey', 'pin', 'otp', 'bearer', 'jwt', 'accessToken', 'apiKey']) {
      expect(boundValueNameIssue(name), name).toContain('looks like a credential')
    }
    for (const name of ['value', 'Secret', 'name']) expect(boundValueNameIssue(name), name).toContain('reserved')
    expect(boundValueNameIssue('1st')).toContain('must start with a letter')
  })

  it('sorts names by code unit like the controller, so an unedited list is unchanged', () => {
    // The controller (CanonicalBoundValues) sorts by byte: host2 before host_name.
    const server = [{ name: 'host2', value: 'v-host2' }, { name: 'host_name', value: 'v-host_name' }]
    const drafts = boundValueDrafts(server)
    expect(toBoundValues(drafts).map(item => item.name)).toEqual(['host2', 'host_name'])
    expect(sameBoundValues(toBoundValues(drafts), server)).toBe(true)
    expect(toBoundValues([newBoundValueDraft('host_name', 'b'), newBoundValueDraft('host2', 'a')]).map(item => item.name))
      .toEqual(['host2', 'host_name'])
  })

  it('validates a set of rows, ignoring blank rows', () => {
    const blank = newBoundValueDraft()
    expect(boundValueDraftsIssue([blank])).toBe('')
    expect(boundValueDraftsIssue([newBoundValueDraft('username', 'svc'), newBoundValueDraft('USERNAME', 'other')])).toContain('listed more than once')
    expect(boundValueDraftsIssue([newBoundValueDraft('username', ' svc')])).toContain('whitespace')
    expect(boundValueDraftsIssue([newBoundValueDraft('username', '')])).toContain('1-1024 bytes')
    expect(boundValueDraftsIssue([newBoundValueDraft('username', 'svc\nload')])).toContain('control characters')
    expect(toBoundValues([newBoundValueDraft('UserName', 'svc'), blank, newBoundValueDraft('domain', 'CORP')]))
      .toEqual([{ name: 'domain', value: 'CORP' }, { name: 'username', value: 'svc' }])
  })

  it('refuses a bound value that repeats the value the same form writes, like the controller', () => {
    const repeated = 'Bound value "username" is the same as the secret value; bound values are shown in clear, so they cannot repeat it.'
    expect(boundValueRepeatingSecretValueIssue([{ name: 'username', value: 'pw' }], 'pw')).toBe(repeated)
    expect(boundValueRepeatingSecretValueIssue([{ name: 'username', value: 'pw' }], ' pw\n'), 'whitespace around the value').toBe(repeated)
    expect(boundValueRepeatingSecretValueIssue([{ name: 'username', value: 'svc' }], 'pw')).toBe('')
    expect(boundValueRepeatingSecretValueIssue([{ name: 'username', value: 'pw' }], ''), 'no value typed yet').toBe('')
    const drafts = [newBoundValueDraft('domain', 'CORP'), newBoundValueDraft('UserName', 'pw')]
    expect(boundValueDraftsIssue(drafts, 'CRM_LOGIN'), 'no value to compare').toBe('')
    expect(boundValueDraftsIssue(drafts, 'CRM_LOGIN', 'pw')).toBe(repeated)
    // A row's own problem comes first, as the controller validates before it compares.
    expect(boundValueDraftsIssue([newBoundValueDraft('password', 'pw')], 'CRM_LOGIN', 'pw')).toContain('looks like a credential')
  })

  it('parses reference targets as the engine does', () => {
    expect(parseSecretReferenceTarget('CRM_LOGIN')).toEqual({ name: 'CRM_LOGIN' })
    expect(parseSecretReferenceTarget('crm.login:UserName')).toEqual({ name: 'crm.login', field: 'username' })
    for (const bad of ['CRM_LOGIN:', ':username', 'CRM_LOGIN:user:name', 'CRM LOGIN']) expect(parseSecretReferenceTarget(bad), bad).toBeNull()
    expect(secretBoundValueReference('CRM_LOGIN', 'username')).toBe('{{secret.CRM_LOGIN:username}}')
  })
})

describe('bound value name parity with the controller', () => {
  it('accepts and refuses exactly the names pkg/credential CheckBoundValueName does', async () => {
    // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const table = JSON.parse(readFileSync(new URL('../../../pkg/credential/testdata/bound_value_names.json', import.meta.url), 'utf8') as string) as {
      names: Array<{ name: string; allowed: boolean }>
    }
    expect(table.names.length).toBeGreaterThan(20)
    for (const entry of table.names) {
      expect(boundValueNameIssue(entry.name) === '', entry.name).toBe(entry.allowed)
    }
  })
})
