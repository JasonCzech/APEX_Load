import { describe, expect, it } from 'vitest'

import {
  boundValueDrafts,
  boundValueDraftsIssue,
  boundValueNameIssue,
  newBoundValueDraft,
  parseSecretReferenceTarget,
  sameBoundValues,
  secretBoundValueReference,
  toBoundValues,
} from './secretBoundValues'

interface BoundValueNameTable { accepted: string[], reserved: string[], credential: string[], grammar: string[] }

// The controller's suite (pkg/credential TestCheckBoundValueNameParityTable)
// reads the same table, so both policies classify every name alike.
async function loadBoundValueNameTable(): Promise<BoundValueNameTable> {
  // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  // @ts-expect-error As above. jsdom's URL is not Node's, so the path is resolved as text.
  const { fileURLToPath } = await import('node:url')
  const here = (fileURLToPath(import.meta.url) as string).replace(/[^/\\]+$/, '')
  const source = readFileSync(`${here}../../../pkg/credential/testdata/bound_value_names.json`, 'utf8') as string
  return JSON.parse(source) as BoundValueNameTable
}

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

  it('classifies every name in the shared parity table as the controller does', async () => {
    const table = await loadBoundValueNameTable()
    for (const list of [table.accepted, table.reserved, table.credential, table.grammar]) expect(list.length).toBeGreaterThan(0)
    for (const name of table.accepted) expect(boundValueNameIssue(name), name).toBe('')
    for (const name of table.reserved) expect(boundValueNameIssue(name), name).toContain('reserved')
    for (const name of table.credential) expect(boundValueNameIssue(name), name).toContain('looks like a credential')
    for (const name of table.grammar) expect(boundValueNameIssue(name), name).toContain('must start with a letter')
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

  it('parses reference targets as the engine does', () => {
    expect(parseSecretReferenceTarget('CRM_LOGIN')).toEqual({ name: 'CRM_LOGIN' })
    expect(parseSecretReferenceTarget('crm.login:UserName')).toEqual({ name: 'crm.login', field: 'username' })
    for (const bad of ['CRM_LOGIN:', ':username', 'CRM_LOGIN:user:name', 'CRM LOGIN']) expect(parseSecretReferenceTarget(bad), bad).toBeNull()
    expect(secretBoundValueReference('CRM_LOGIN', 'username')).toBe('{{secret.CRM_LOGIN:username}}')
  })
})
